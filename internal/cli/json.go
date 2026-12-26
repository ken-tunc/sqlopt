package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/ken-tunc/sqlopt/internal/schema"
)

// findTypes makes sure that the Go types of JSON columns exist and that the
// generated package can import them. It adds the names of their packages.
func findTypes(cfg *Config, docs schema.Docs) error {
	pkgs := map[string]*goPackage{}
	for _, key := range slices.Sorted(maps.Keys(docs)) {
		t := docs[key]
		p := pkgs[t.Import]
		if p == nil {
			var err error
			if p, err = loadPackage(cfg, t.Import); err != nil {
				return fmt.Errorf("json: type %s of %s: %w", t, key, err)
			}
			pkgs[t.Import] = p
		}
		if why, ok := p.types[t.Name]; !ok || why != "" {
			if !ok {
				why = "the package has no such type"
			}
			return fmt.Errorf("json: type %s of %s: %s", t, key, why)
		}
		t.Package = p.name
		docs[key] = t
	}
	return nil
}

type goPackage struct {
	name  string
	types map[string]string // name -> why it cannot be used, or ""
}

func loadPackage(cfg *Config, path string) (*goPackage, error) {
	// With -e, because the generated package may not exist yet, or not compile.
	cmd := exec.Command("go", "list", "-e", "-deps", "-json=ImportPath,Name,Dir,GoFiles,CgoFiles,DepOnly,Error", "--", path)
	cmd.Dir = cfg.dir
	out, err := output(cmd)
	if err != nil {
		return nil, err
	}
	p := &goPackage{types: map[string]string{}}
	for dec := json.NewDecoder(bytes.NewReader(out)); ; {
		var l struct {
			ImportPath, Name, Dir string
			GoFiles, CgoFiles     []string
			DepOnly               bool
			Error                 *struct{ Err string }
		}
		if err := dec.Decode(&l); err == io.EOF {
			return p, nil
		} else if err != nil {
			return nil, err
		}
		switch {
		case l.ImportPath == cfg.Import:
			return nil, fmt.Errorf("its package uses the generated package %s, which has to import it", cfg.Import)
		case l.DepOnly:
			continue
		case l.Error != nil:
			return nil, errors.New(l.Error.Err)
		case l.Name == "main":
			return nil, errors.New("package main cannot be imported")
		}
		p.name = l.Name
		for _, name := range slices.Concat(l.GoFiles, l.CgoFiles) {
			if err := p.read(filepath.Join(l.Dir, name)); err != nil {
				return nil, err
			}
		}
	}
}

func (p *goPackage) read(file string) error {
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, s := range g.Specs {
			t, ok := s.(*ast.TypeSpec)
			if !ok {
				continue
			}
			why := ""
			if t.TypeParams != nil {
				why = "it is generic; define a type for the case that you need"
			} else if _, ok := t.Type.(*ast.InterfaceType); ok {
				why = "it is an interface, which cannot be read"
			}
			p.types[t.Name.Name] = why
		}
	}
	return nil
}
