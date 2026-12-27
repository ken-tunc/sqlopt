package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLintTransactions(t *testing.T) {
	use := func(pkg, call string) string {
		return "package " + pkg + "\n\nimport \"example.com/app/gen\"\n\nfunc save(db *gen.DB) error {\n\treturn db.Tx(func(tx *gen.Tx) error { return " + call + ".Save() })\n}\n"
	}
	const outside = ":6:47: db runs outside the transaction; use tx\n"
	dir := project(t, map[string]string{
		"sqlopt.json":           config + `, "allow_dirs": ["testdb"]}`,
		"gen/internal/rt/rt.go": "package rt\n\ntype Execer interface{ Exec() error }\n",
		"gen/db.go": `package gen

import "example.com/app/gen/internal/rt"

type Queries struct{ db rt.Execer }
type DB struct{ Queries }
type Tx struct{ Queries }

func (q *Queries) Save() error { return q.db.Exec() }
func (db *DB) Tx(fn func(*Tx) error) error { return fn(&Tx{}) }
`,
		"ok/ok.go":             use("ok", "tx"),
		"testdb/deep/db.go":    use("deep", "db"),
		"unrelated/x.go":       "package unrelated\n",
		"store/store.go":       "package store\n\nimport \"example.com/app/gen\"\n\ntype Tx = gen.Tx\n\ntype Store struct{ DB *gen.DB }\n",
		"store/export_test.go": "package store\n\nfunc (s *Store) ForTest() *Store { return s }\n",
		// Both packages must agree on the Store that has the method ForTest.
		"wrap/wrap.go": "package wrap\n\nimport \"example.com/app/store\"\n\nfunc Wrap(s *store.Store) *store.Store { return s }\n",
		"store/store_test.go": `package store_test

import (
	"testing"

	"example.com/app/store"
	"example.com/app/wrap"
)

func Test(t *testing.T) {
	s := wrap.Wrap(new(store.Store).ForTest()).ForTest()
	_ = s.DB.Tx(func(tx *store.Tx) error { return tx.Save() })
}
`,
	})
	if status, out, errs := sqlopt(dir, "lint"); status != 0 || out != "" {
		t.Fatal(out, errs)
	}
	at := func(name string) string { return filepath.Join(dir, name) }

	put(t, dir, "ok/ok.go", use("ok", "db"))
	put(t, dir, "ok/z.go", "package ok\n\nimport \"example.com/app/gen\"\n\nfunc z(db *gen.DB, tx *gen.Tx) {\n\t_ = db.Save()\n\t_ = db.Save()\n}\n")
	put(t, dir, "ok/in_test.go", strings.Replace(use("ok", "db"), "save", "saveInTest", 1))
	put(t, dir, "ok/out_test.go", use("ok_test", "db"))
	// Without an import of the generated package.
	put(t, dir, "store/more_test.go", "package store_test\n\nimport \"example.com/app/store\"\n\nfunc save(s *store.Store, tx *store.Tx) { _ = s.DB.Save() }\n")
	want := at("ok/ok.go") + outside +
		at("ok/z.go") + ":6:6: db runs outside the transaction; use tx\n" +
		at("ok/z.go") + ":7:6: db runs outside the transaction; use tx\n" +
		at("ok/in_test.go") + outside +
		at("ok/out_test.go") + outside +
		at("store/more_test.go") + ":5:47: s.DB runs outside the transaction; use tx\n"
	status, out, errs := sqlopt(dir, "lint")
	if status != 1 || out != "" || len(errs) != len(want) {
		t.Errorf("%d %s\n got %s\nwant %s", status, out, errs, want)
	}
	for _, line := range strings.SplitAfter(want, "\n") {
		if !strings.Contains(errs, line) {
			t.Errorf("%q not in %s", line, errs)
		}
	}
	for _, name := range []string{"ok/z.go", "ok/in_test.go", "ok/out_test.go", "store/more_test.go"} {
		os.Remove(at(name))
	}
	put(t, dir, "ok/ok.go", use("ok", "tx"))

	// Errors that are ignored come in the order of the file, with the others.
	put(t, dir, "ok/z.go", "package ok\n\nimport \"example.com/app/gen\"\n\nfunc z(db *gen.DB, tx *gen.Tx) {\n\ttx.Save()\n\tdb.Save()\n\t_ = tx.Save()\n}\n")
	want = at("ok/z.go") + ":6:2: the error of tx.Save is ignored; check it, or assign it to _\n" +
		at("ok/z.go") + ":7:2: db runs outside the transaction; use tx\n" +
		at("ok/z.go") + ":7:2: the error of db.Save is ignored; check it, or assign it to _\n"
	if status, out, errs := sqlopt(dir, "lint"); status != 1 || out != "" || errs != want {
		t.Errorf("%d %s\n got %s\nwant %s", status, out, errs, want)
	}
	os.Remove(at("ok/z.go"))

	// What is not part of the build is named, unless it cannot matter.
	put(t, dir, "ok/tagged.go", "//go:build special\n\n"+strings.Replace(use("ok", "db"), "save", "tagged", 1))
	put(t, dir, "ok/twice.go", "//go:build special\n\npackage ok\n\nimport \"example.com/app/gen\"\nimport again \"example.com/app/gen\"\n\nvar _ gen.DB\nvar _ again.DB\n")
	put(t, dir, "ok/harmless.go", "//go:build special\n\npackage ok\n\nimport \"os\"\n\nvar _ os.File\n")
	const not = ": NOT checked for wrong uses of queries: not part of this build\n"
	if status, out, errs := sqlopt(dir, "lint"); status != 0 || out != at("ok/tagged.go")+not+at("ok/twice.go")+not {
		t.Error(status, out, errs)
	}
	t.Setenv("GOFLAGS", "-tags=special")
	if status, out, errs := sqlopt(dir, "lint"); status != 1 || out != "" || errs != at("ok/tagged.go")+":8:47: db runs outside the transaction; use tx\n" {
		t.Error(status, out, errs)
	}
	t.Setenv("GOFLAGS", "")

	// Only an exempt directory imports the generated package.
	exempt := project(t, map[string]string{
		"gen/db.go":      "package gen\n\ntype DB struct{}\ntype Tx struct{}\n\nfunc (*DB) Save() {}\n",
		"store/store.go": "package store\n\nimport \"example.com/app/gen\"\n\ntype Tx = gen.Tx\n\nvar DB *gen.DB\n",
		"use/use.go":     "package use\n\nimport \"example.com/app/store\"\n\nfunc save(tx *store.Tx) { store.DB.Save() }\n",
	})
	for _, c := range []string{config + `, "allow_dirs": ["store"]}`, config + "}"} {
		put(t, exempt, "sqlopt.json", c)
		if status, out, errs := sqlopt(exempt, "lint"); status != 1 || out != "" || errs != filepath.Join(exempt, "use/use.go")+":5:27: store.DB runs outside the transaction; use tx\n" {
			t.Error(status, out, errs)
		}
	}

	// The compiler sees other code than lint does.
	put(t, dir, "overlay/ok.go", use("ok", "tx"))
	put(t, dir, "overlay/overlay.json", `{"Replace": {"`+at("ok/ok.go")+`": "`+at("overlay/ok.go")+`"}}`)
	put(t, dir, "ok/ok.go", use("ok", "nothing"))
	t.Setenv("GOFLAGS", "-overlay="+at("overlay/overlay.json"))
	if status, _, errs := sqlopt(dir, "lint"); status != 1 || !strings.Contains(errs, "reading the types of example.com/app/ok: "+at("ok/ok.go")+":6:47: undefined: nothing") {
		t.Error(status, errs)
	}
	// But lint does not read what cannot use a transaction.
	put(t, dir, "ok/ok.go", use("ok", "tx"))
	put(t, dir, "overlay/x/x.go", "package unrelated\n")
	put(t, dir, "overlay/overlay.json", `{"Replace": {"`+at("unrelated/x.go")+`": "`+at("overlay/x/x.go")+`"}}`)
	put(t, dir, "unrelated/x.go", "package unrelated\n\nvar x int = nothing\n")
	if status, _, errs := sqlopt(dir, "lint"); status != 0 {
		t.Error(errs)
	}
	put(t, dir, "unrelated/x.go", "package unrelated\n")
	t.Setenv("GOFLAGS", "")
	os.RemoveAll(at("overlay"))
	put(t, dir, "ok/ok.go", use("ok", "tx"))

	// Imports are checked as well, and code that does not compile is an error.
	put(t, dir, "ok/tagged.go", "package ok\n\nimport _ \"database/sql\"\n\nvar x int = \"\"\n")
	if status, _, errs := sqlopt(dir, "lint"); status != 1 || !strings.Contains(errs, "import of database/sql is not allowed") || !strings.Contains(errs, "cannot use \"\"") {
		t.Error(status, errs)
	}
}
