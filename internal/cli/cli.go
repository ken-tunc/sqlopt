// Package cli is the command that every database module offers.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/ken-tunc/sqlopt/internal/check"
	"github.com/ken-tunc/sqlopt/internal/gen"
	"github.com/ken-tunc/sqlopt/internal/query"
	"github.com/ken-tunc/sqlopt/internal/schema"
)

// Config is sqlopt.json. Paths are relative to the file.
type Config struct {
	Schema  string `json:"schema"`  // SQL file that creates the tables
	Queries string `json:"queries"` // directory of the .sql files
	Out     string `json:"out"`     // directory of the generated package
	Package string `json:"package"` // its name
	Import  string `json:"import"`  // its import path

	// Driver replaces the database/sql driver of the generated code.
	Driver *Driver `json:"driver"`

	// Require maps a table to the column that every use of it must compare
	// with a value, such as the tenant.
	Require map[string]string `json:"require"`
	// Through maps a table without such a column to the foreign key that leads to
	// the table it belongs to. Shared lists tables that belong to no tenant.
	Through map[string]string `json:"through"`
	Shared  []string          `json:"shared"`
	// TenantFrom lists the directories of the packages that may choose the tenant
	// with ForTenant. Those below them are not included.
	TenantFrom []string `json:"tenant_from"`
	// Types maps table.column to the name of a Go type, for keys without a
	// foreign key.
	Types map[string]string `json:"types"`
	// JSON maps table.column to the Go type of the JSON documents in the column,
	// with its import path.
	JSON map[string]string `json:"json"`
	// Sampled lists queries with too many combinations to check them all.
	Sampled []string `json:"sampled"`
	// AllowDirs may import database packages, AllowImports may be imported
	// anywhere although they use database/sql.
	AllowDirs    []string `json:"allow_dirs"`
	AllowImports []string `json:"allow_imports"`

	dir string
}

// Driver is a database/sql driver that takes and returns the same values as the
// usual one, such as a wrapper around it.
type Driver struct {
	Name   string `json:"name"`   // for sql.Open
	Import string `json:"import"` // package that registers it
}

func load(file string) (*Config, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	c := &Config{dir: filepath.Dir(file)}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(c); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	for name, v := range map[string]string{"schema": c.Schema, "queries": c.Queries, "out": c.Out, "package": c.Package, "import": c.Import} {
		if v == "" {
			return nil, fmt.Errorf("%s: %q is missing", file, name)
		}
	}
	if c.Driver != nil && (c.Driver.Name == "" || c.Driver.Import == "") {
		return nil, fmt.Errorf("%s: \"driver\" needs a \"name\" and an \"import\"", file)
	}
	return c, nil
}

const usage = `usage: %s gen|check|lint [sqlopt.json]
       %[1]s version

  gen    check the queries against the database and write the Go code
  check  do the same, but only compare the code with what is there; also lint
  lint   find imports with which Go code could run SQL itself, queries that run
         outside a transaction although they are written inside one, and packages
         that choose the tenant without being listed for it
`

// Main runs the command and returns the exit status.
func Main(ctx context.Context, d check.Dialect, args []string, stdout, stderr io.Writer) int {
	name := filepath.Base(args[0])
	if len(args) == 2 && args[1] == "version" {
		fmt.Fprintln(stdout, name, version(debug.ReadBuildInfo()), runtime.Version())
		return 0
	}
	file := "sqlopt.json"
	if len(args) == 3 {
		file = args[2]
	}
	if len(args) < 2 || len(args) > 3 || !slices.Contains([]string{"gen", "check", "lint"}, args[1]) {
		fmt.Fprintf(stderr, usage, name)
		return 2
	}
	if err := run(ctx, d, args[1], file, stdout); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// version is that of the database module, which is always that of the core too.
func version(info *debug.BuildInfo, ok bool) string {
	if !ok || info.Main.Version == "" {
		return "(unknown version)"
	}
	return info.Main.Version
}

func run(ctx context.Context, d check.Dialect, command, file string, stdout io.Writer) error {
	cfg, err := load(file)
	if err != nil {
		return err
	}
	name, pkg, module := d.Driver()
	if cfg.Driver == nil {
		cfg.Driver = &Driver{Name: name, Import: pkg}
	} else if d.ReuseStatements() { // which needs to know how the driver works
		return fmt.Errorf("%s: \"driver\" cannot be set for this database; the generated code works with %s only", file, pkg)
	}
	if command == "lint" {
		return lint(cfg, module, stdout)
	}
	files, err := build(ctx, cfg, d, stdout)
	if err != nil {
		return err
	}
	out := filepath.Join(cfg.dir, cfg.Out)
	if command == "check" {
		return errors.Join(compare(out, files), lint(cfg, module, stdout))
	}
	return write(out, files)
}

// build checks every query and returns the generated files.
func build(ctx context.Context, cfg *Config, d check.Dialect, stdout io.Writer) (_ map[string][]byte, err error) {
	ddl, err := os.ReadFile(filepath.Join(cfg.dir, cfg.Schema))
	if err != nil {
		return nil, err
	}
	s, err := d.Open(ctx, string(ddl))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", cfg.Schema, err)
	}
	defer func() { err = errors.Join(err, s.Close()) }()
	cat := s.Catalog()
	ids, err := schema.FindIDs(cat, cfg.Types)
	if err != nil {
		return nil, err
	}
	tenant, first := "", ""
	for _, table := range slices.Sorted(maps.Keys(cfg.Require)) {
		column := cfg.Require[table]
		if cat.Column(table, column) == nil {
			return nil, fmt.Errorf("require: no column %s.%s in the schema", table, column)
		}
		id := ids[schema.Key(table, column)]
		if id == "" {
			return nil, fmt.Errorf("require: %s.%s has no Go type of its own, so another value could be passed by mistake; add a foreign key, or an entry under \"types\"", table, column)
		}
		if tenant != "" && id != tenant {
			return nil, fmt.Errorf("require: %s is %s and %s.%s is %s, but there can be only one kind of tenant; name one type for both under \"types\" if they are the same", first, tenant, table, column, id)
		}
		if tenant == "" {
			tenant, first = id, schema.Key(table, column)
		}
	}
	classes, err := schema.FindClasses(cat, cfg.Require, cfg.Through, cfg.Shared)
	if err != nil {
		return nil, err
	}
	docs, err := schema.FindDocs(cat, ids, cfg.JSON)
	if err != nil {
		return nil, err
	}
	if err := findTypes(cfg, docs); err != nil {
		return nil, err
	}
	in := gen.Input{Package: cfg.Package, Import: cfg.Import, Driver: cfg.Driver.Name, DriverPkg: cfg.Driver.Import, Placeholder: d.Placeholder(), Catalog: cat, IDs: ids, Docs: docs}
	in.TxOptions = d.TxOptions()
	in.Tenant = tenant
	in.Reuse = d.ReuseStatements()
	for _, name := range slices.Sorted(maps.Keys(classes.Guarded)) {
		in.Guarded = append(in.Guarded, cat.Table(name).Path)
	}
	opt := check.Options{Placeholder: d.Placeholder(), Classes: *classes, IDs: ids, Docs: docs, Sampled: cfg.Sampled}
	files, err := queryFiles(filepath.Join(cfg.dir, cfg.Queries))
	if err != nil {
		return nil, err
	}
	unused := slices.Clone(cfg.Sampled)
	var errs []error
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		qs, err := query.Parse(f, string(src), query.Options{Lex: d.Lex(), Require: classes.Require, Aliases: classes.Aliases, Through: classes.Through, Guarded: classes.Guarded})
		if err != nil {
			errs = append(errs, err)
		}
		out := gen.File{Name: f}
		for _, q := range qs {
			r, err := check.Query(ctx, s, f, q, opt)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			how := ""
			if !r.Complete {
				how = ", NOT all: only pairs of fragments"
				unused = slices.DeleteFunc(unused, func(n string) bool { return n == q.Name })
			}
			fmt.Fprintf(stdout, "%s: %d combinations checked%s\n", q.Name, r.Checked, how)
			out.Queries = append(out.Queries, r)
		}
		in.Files = append(in.Files, out)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if len(unused) > 0 {
		return nil, fmt.Errorf("sampled: %s does not exist or needs no sampling; remove it", unused[0])
	}
	return gen.Generate(in)
}

func queryFiles(dir string) ([]string, error) {
	list, err := os.ReadDir(dir) // sorted by name
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range list {
		name := e.Name()
		switch {
		case e.IsDir():
			return nil, fmt.Errorf("%s: sub-directories are not read; move the files up", filepath.Join(dir, name))
		case !strings.HasSuffix(name, ".sql"):
		case name[0] == '_' || name[0] == '.':
			return nil, fmt.Errorf("%s: Go ignores files that start with %q; rename it", filepath.Join(dir, name), name[:1])
		default:
			out = append(out, filepath.Join(dir, name))
		}
	}
	return out, nil
}

// write replaces the generated package.
func write(out string, files map[string][]byte) error {
	old, err := existing(out)
	if err != nil {
		return err
	}
	for _, name := range old { // before anything is removed
		p := filepath.Join(out, name)
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if !bytes.HasPrefix(src, []byte(gen.Header)) {
			return fmt.Errorf("%s was not generated by sqlopt; move it away", p)
		}
	}
	for _, name := range old {
		if err := os.Remove(filepath.Join(out, name)); err != nil {
			return err
		}
	}
	for name, data := range files {
		p := filepath.Join(out, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// compare reports generated files that were edited, are missing or are extra.
func compare(out string, files map[string][]byte) error {
	old, err := existing(out)
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range old {
		if files[name] == nil {
			errs = append(errs, fmt.Errorf("%s is not what the .sql files generate; remove it", filepath.Join(out, name)))
		}
	}
	for name, want := range files {
		p := filepath.Join(out, name)
		if got, err := os.ReadFile(p); err != nil {
			errs = append(errs, err)
		} else if !bytes.Equal(got, want) {
			errs = append(errs, fmt.Errorf("%s is not what the .sql files generate; run gen", p))
		}
	}
	return errors.Join(errs...)
}

// existing lists the files below out.
func existing(out string) (names []string, err error) {
	err = filepath.WalkDir(out, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel, err := filepath.Rel(out, p)
		names = append(names, filepath.ToSlash(rel))
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return names, err
}
