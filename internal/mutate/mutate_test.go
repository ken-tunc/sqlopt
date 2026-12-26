package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestRun plants a gap in the tests of a small package and expects exactly
// that gap to be found, and a stale or missing entry in the list to matter.
func TestRun(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		f := filepath.Join(dir, name)
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return f
	}
	write("go.mod", "module example.com/p\n\ngo 1.27\n")
	write("p.go", `package p

func Max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func Count(s []string) (n int) {
	for range s {
		n++
	}
	return n
}
`)
	tests := `package p

import "testing"

func Test(t *testing.T) {
	if Max(1, 2) != 2 || Max(2, 1) != 2 {
		t.Fail()
	}
	%
}
`
	t.Chdir(dir)
	base := filepath.Base(dir)
	equal := base + "/p.go Max: a > b => >= # a equals b\n"
	gap := base + "/p.go Count: remove n++ # not tested\n"
	for _, c := range []struct {
		name, count, list string
		ok                bool
	}{
		{"gap", "", equal, false},
		{"gap accepted", "", equal + gap, true},
		{"no gap", "if Count([]string{\"a\"}) != 1 { t.Fail() }", "# comment\n\n" + equal, true},
		{"stale entry", "if Count([]string{\"a\"}) != 1 { t.Fail() }", equal + gap, false},
		{"missing entry", "if Count([]string{\"a\"}) != 1 { t.Fail() }", "", false},
	} {
		before, after := tests[:len(tests)-5], tests[len(tests)-3:]
		write("p_test.go", before+"\t"+c.count+after)
		ok, err := run([]string{"."}, write("list.txt", c.list), 2)
		if err != nil || ok != c.ok {
			t.Errorf("%s: got %v, %v", c.name, ok, err)
		}
	}
	if _, err := run([]string{"."}, write("list.txt", "x y"), 1); err == nil {
		t.Error("an entry without a reason must be an error")
	}
	write("p_test.go", "package p\n\nimport \"testing\"\n\nfunc Test(t *testing.T) { t.Fail() }\n")
	if _, err := run([]string{"."}, "", 1); err == nil {
		t.Error("tests that fail anyway must be an error")
	}
}
