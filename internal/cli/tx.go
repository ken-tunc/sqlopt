package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ken-tunc/sqlopt/internal/txuse"
)

// builtPackage is a package as "go list" describes it. That of a test has a path
// like "a [a.test]".
type builtPackage struct {
	Dir        string
	ImportPath string
	Export     string // file with its types
	GoFiles    []string
	Imports    []string
}

// lintTx finds queries that run outside a transaction by mistake, that never run,
// or whose errors are ignored, and packages that choose the tenant without being in
// from. It needs types, so the code must compile, and sees only the files of this platform and
// its build tags. It names the others on stdout if they could matter.
func lintTx(cfg *Config, root string, skip, from map[string]bool, imports []goImport, stdout io.Writer) error {
	unread := map[string]bool{}
	for _, im := range imports {
		if im.path == cfg.Import {
			unread[im.at.Filename] = true
		}
	}
	if len(unread) == 0 && len(cfg.AllowDirs) == 0 {
		return nil // nothing can name the type of a transaction
	}
	if _, err := os.Stat(filepath.Join(cfg.dir, cfg.Out)); errors.Is(err, fs.ErrNotExist) {
		return nil // there is nothing to compile with yet, which check reports
	}
	pkgs, err := listPackages(root)
	if err != nil {
		return err
	}
	var errs []error
	seen := map[string]bool{} // files are read again together with their tests
	uses := map[string]bool{cfg.Import: true}
	for _, p := range pkgs { // a package comes after everything it imports
		if !slices.ContainsFunc(p.Imports, func(im string) bool { return uses[im] }) {
			continue
		}
		uses[p.ImportPath] = true
		if skipped(p.Dir, skip) {
			continue
		}
		fset := token.NewFileSet()
		found, files, err := findTx(cfg.Import, from[p.Dir], fset, p, pkgs)
		if err != nil {
			return errors.Join(append(errs, err)...)
		}
		for _, f := range found {
			if at := fset.PositionFor(f.Pos, false); !seen[at.Filename] {
				errs = append(errs, fmt.Errorf("%s: %s", at, f.Msg))
			}
		}
		for _, f := range files {
			seen[f] = true
			delete(unread, f)
		}
	}
	for _, im := range imports { // in the order of the files
		if unread[im.at.Filename] {
			delete(unread, im.at.Filename)
			fmt.Fprintf(stdout, "%s: NOT checked for wrong uses of queries: not part of this build\n", im.at.Filename)
		}
	}
	return errors.Join(errs...)
}

// skipped reports whether dir is one of the directories, or below one.
func skipped(dir string, skip map[string]bool) bool {
	for ; !skip[dir]; dir = filepath.Dir(dir) {
		if dir == filepath.Dir(dir) {
			return false
		}
	}
	return true
}

// listPackages compiles the module and its tests, and returns their packages
// with everything they import. A package comes after its imports.
func listPackages(root string) ([]*builtPackage, error) {
	cmd := exec.Command("go", "list", "-test", "-deps", "-export", "-json=Dir,ImportPath,Export,GoFiles,Imports", "./...")
	cmd.Dir = root
	out, err := output(cmd)
	if err != nil {
		return nil, err
	}
	var pkgs []*builtPackage
	for dec := json.NewDecoder(bytes.NewReader(out)); ; {
		p := new(builtPackage)
		if err := dec.Decode(p); err == io.EOF {
			return pkgs, nil
		} else if err != nil {
			return nil, err
		}
		pkgs = append(pkgs, p)
	}
}

// findTx reads one package. chooses tells that it may choose the tenant. It also returns the names of the files.
func findTx(gen string, chooses bool, fset *token.FileSet, p *builtPackage, pkgs []*builtPackage) ([]txuse.Finding, []string, error) {
	var names []string
	var files []*ast.File
	for _, name := range p.GoFiles {
		if filepath.IsAbs(name) {
			continue // the main function of a test, which go wrote
		}
		name = filepath.Join(p.Dir, name)
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, nil, err
		}
		names, files = append(names, name), append(files, f)
	}
	// Types refer to a package by its path without the name of a test, so what
	// has been imported cannot be shared between packages.
	export := map[string]string{}
	for _, im := range pkgs {
		if slices.Contains(p.Imports, im.ImportPath) {
			export[plain(im.ImportPath)] = im.Export
		}
	}
	imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) { return os.Open(export[path]) })
	conf := types.Config{Importer: imp}
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	if _, err := conf.Check(plain(p.ImportPath), fset, files, info); err != nil {
		return nil, nil, fmt.Errorf("reading the types of %s: %w", p.ImportPath, err)
	}
	found := append(txuse.Find(gen, files, info), txuse.Forgotten(gen, files, info)...)
	if !chooses {
		for _, f := range txuse.Tenants(gen, files, info) {
			// Tests may. A //line comment could give any file the name of a test.
			if !strings.HasSuffix(fset.PositionFor(f.Pos, false).Filename, "_test.go") {
				found = append(found, f)
			}
		}
	}
	slices.SortStableFunc(found, func(a, b txuse.Finding) int { return int(a.Pos - b.Pos) })
	return found, names, nil
}

// plain removes the name of the test from "a [a.test]".
func plain(path string) string {
	path, _, _ = strings.Cut(path, " ")
	return path
}
