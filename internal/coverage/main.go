// Command coverage merges the profiles of several modules into one table in
// Markdown, and compares it with the profiles of another version. It uses the
// standard library only.
//
//	go run ./internal/coverage directory [directory of the base]
//
// A statement is covered if any test of any module runs it: the tests of the
// databases also run the core.
package main

import (
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const module = "github.com/ken-tunc/sqlopt/"

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(dirs []string, w io.Writer) error {
	if len(dirs) != 1 && len(dirs) != 2 {
		return fmt.Errorf("usage: coverage directory [directory of the base]")
	}
	head, err := read(dirs[0])
	if err != nil {
		return err
	}
	var base map[string]count
	if len(dirs) == 2 {
		if base, err = read(dirs[1]); err != nil {
			return err
		}
	}
	_, err = io.WriteString(w, report(head, base))
	return err
}

// count is the number of statements, and of those that a test runs.
type count struct{ covered, total int }

// tenths returns the percentage times ten, rounded down so that only full
// coverage reads as 100%.
func (c count) tenths() int { return 1000 * c.covered / c.total }

// read merges the profiles in a directory and counts per package.
func read(dir string) (map[string]count, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.out"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no profile (*.out) in %s", dir)
	}
	type block struct {
		statements int
		covered    bool
	}
	blocks := map[string]block{} // by file and position
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		for i, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if strings.HasPrefix(l, "mode: ") {
				continue
			}
			// file.go:line.column,line.column statements runs
			f := strings.Fields(l)
			if len(f) != 3 {
				return nil, fmt.Errorf("%s:%d: not a line of a profile: %q", file, i+1, l)
			}
			n, err := strconv.Atoi(f[1])
			if err != nil {
				return nil, fmt.Errorf("%s:%d: %w", file, i+1, err)
			}
			blocks[f[0]] = block{n, blocks[f[0]].covered || f[2] != "0"}
		}
	}
	pkgs := map[string]count{}
	for pos, b := range blocks {
		file, _, _ := strings.Cut(pos, ":")
		pkg := strings.TrimPrefix(path.Dir(file), module)
		if b.statements == 0 || !reported(pkg) {
			continue
		}
		c := pkgs[pkg]
		c.total += b.statements
		if b.covered {
			c.covered += b.statements
		}
		pkgs[pkg] = c
	}
	return pkgs, nil
}

// reported leaves out the helpers of the tests and the code generated for them.
func reported(pkg string) bool {
	return !strings.Contains(pkg, "/roundtrip/") && !strings.Contains(pkg, "/rowsecurity/") && !strings.HasSuffix(pkg, "/testdb") &&
		pkg != "internal/property" && pkg != "internal/model"
}

func report(head, base map[string]count) string {
	var b strings.Builder
	b.WriteString("### Coverage\n\n| Package | Coverage | Change | Statements not covered |\n| :-- | --: | --: | --: |\n")
	var all, allBase count
	for _, c := range base {
		allBase.covered += c.covered
		allBase.total += c.total
	}
	row := func(name string, c, old count) {
		change := "n/a"
		if old.total > 0 {
			change = "="
			if d := c.tenths() - old.tenths(); d != 0 {
				change = fmt.Sprintf("%+.1f", float64(d)/10)
			}
		}
		fmt.Fprintf(&b, "| %s | %.1f%% | %s | %d |\n", name, float64(c.tenths())/10, change, c.total-c.covered)
	}
	for _, pkg := range slices.Sorted(maps.Keys(head)) {
		c := head[pkg]
		all.covered += c.covered
		all.total += c.total
		row("`"+pkg+"`", c, base[pkg])
	}
	if all.total > 0 {
		row("**Total**", all, allBase)
	}
	return b.String()
}
