package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ken-tunc/sqlopt/internal/gen"
)

// never may not be imported outside the generated code: these run SQL, or get
// around Go's rules about what is not exported.
var never = []string{"database/sql", "database/sql/driver", "unsafe", "C", "plugin"}

// goImport is one import in the user's code.
type goImport struct {
	at   token.Position
	path string
}

// lint rejects imports with which hand-written Go could run SQL, reading files
// whatever their build tags are, and queries that miss their transaction or
// never run.
func lint(cfg *Config, driverModule string, stdout io.Writer) error {
	root, module, err := findModule(cfg.dir)
	if err != nil {
		return err
	}
	skip := map[string]bool{}
	for _, a := range append([]string{cfg.Out}, cfg.AllowDirs...) {
		p, err := filepath.Abs(filepath.Join(cfg.dir, a))
		if err != nil {
			return err
		}
		if real, err := filepath.EvalSymlinks(p); err == nil { // else it does not exist
			p = real
		}
		skip[p] = true
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return err
	}
	imports, err := findImports(root, skip)
	if err != nil {
		return err
	}
	var errs []error
	var outside []string // packages of other modules, unless they do not exist
	for _, im := range imports {
		switch {
		case slices.Contains(never, im.path):
			errs = append(errs, fmt.Errorf("%s: import of %s is not allowed; write the query in %s", im.at, im.path, cfg.Queries))
		case im.path == cfg.Import || im.path == cfg.Import+"/"+gen.RangePackage || within(im.path, module) && inModule(root, strings.TrimPrefix(im.path, module)):
		case slices.ContainsFunc(cfg.AllowImports, func(a string) bool { return within(im.path, a) }):
		case within(im.path, driverModule):
			errs = append(errs, fmt.Errorf("%s: import of %s is not allowed; it is the database driver", im.at, im.path))
		default:
			outside = append(outside, im.path)
		}
	}
	reach, err := reachSQL(root, outside)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, im := range imports {
		if why := reach[im.path]; why != "" {
			errs = append(errs, fmt.Errorf("%s: import of %s is not allowed: %s; if it is harmless, list it under allow_imports", im.at, im.path, why))
		}
	}
	return errors.Join(append(errs, lintTx(cfg, root, skip, imports, stdout))...)
}

// within reports whether path is the package or module, or below it.
func within(path, module string) bool {
	return path == module || strings.HasPrefix(path, module+"/")
}

// inModule reports whether the package in the directory dir below root belongs
// to the module, so that findImports has read it. Another module can have a path
// that starts in the same way, and links are not followed.
func inModule(root, dir string) bool {
	p := root
	for _, name := range strings.FieldsFunc(dir, func(r rune) bool { return r == '/' }) {
		p = filepath.Join(p, name)
		if e, err := os.Lstat(p); err != nil || !e.IsDir() {
			return false
		}
		if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
			return false
		}
	}
	return true
}

// findModule returns the directory and the path of the module around dir.
func findModule(dir string) (root, module string, err error) {
	cmd := exec.Command("go", "list", "-m", "-json")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := output(cmd)
	if err != nil {
		return "", "", err
	}
	var m struct{ Path, Dir string }
	if err := json.Unmarshal(out, &m); err != nil {
		return "", "", err
	}
	if m.Dir == "" {
		return "", "", fmt.Errorf("no go.mod found around %s", dir)
	}
	return m.Dir, m.Path, nil
}

func output(cmd *exec.Cmd) ([]byte, error) {
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w\n%s", strings.Join(cmd.Args, " "), err, &stderr)
	}
	return out, nil
}

func findImports(root string, skip map[string]bool) ([]goImport, error) {
	var out []goImport
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			_, err := os.Stat(filepath.Join(p, "go.mod"))
			if skip[p] || p != root && err == nil || p == filepath.Join(root, "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, im := range f.Imports {
			path, err := strconv.Unquote(im.Path.Value)
			if err != nil {
				return err
			}
			out = append(out, goImport{fset.Position(im.Pos()), path})
		}
		return nil
	})
	return out, err
}

// reachSQL tells for every package that uses database/sql, itself or through
// others, why it is not allowed. What cannot be found out is not allowed.
func reachSQL(root string, pkgs []string) (map[string]string, error) {
	if len(pkgs) == 0 {
		return nil, nil
	}
	cmd := exec.Command("go", append([]string{"list", "-e", "-deps", "-json=ImportPath,Imports,Incomplete", "--"}, pkgs...)...)
	cmd.Dir = root
	out, err := output(cmd)
	if err != nil {
		return nil, err
	}
	// -deps lists a package after everything it imports.
	why := map[string]string{}
	for _, p := range pkgs {
		why[p] = "go list does not find it"
	}
	for dec := json.NewDecoder(bytes.NewReader(out)); ; {
		var p struct {
			ImportPath string
			Imports    []string
			Incomplete bool
		}
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		why[p.ImportPath] = ""
		switch {
		case p.ImportPath == "database/sql":
			why[p.ImportPath] = "it runs SQL"
		case p.Incomplete:
			why[p.ImportPath] = "go list cannot load it"
		}
		for _, im := range p.Imports {
			if why[p.ImportPath] == "" && why[im] != "" {
				why[p.ImportPath] = "it uses database/sql"
				if im != "database/sql" {
					why[p.ImportPath] += " through " + im
				}
			}
		}
	}
	return why, nil
}
