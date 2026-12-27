package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// profiles writes files, given as name and content in turn, to a directory.
func profiles(t *testing.T, files ...string) string {
	t.Helper()
	dir := t.TempDir()
	for i := 0; i < len(files); i += 2 {
		if err := os.WriteFile(filepath.Join(dir, files[i]), []byte(files[i+1]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const table = `### Coverage

| Package | Coverage | Change | Statements not covered |
| :-- | --: | --: | --: |
`

func TestReport(t *testing.T) {
	const m = "github.com/ken-tunc/sqlopt/"
	head := profiles(t,
		// The second block is run by one test binary only, the third by another module.
		"core.out", "mode: set\n"+
			m+"internal/rt/rt.go:1.1,2.2 996 1\n"+
			m+"internal/rt/rt.go:3.1,4.2 1 1\n"+
			m+"internal/rt/rt.go:3.1,4.2 1 0\n"+
			m+"internal/rt/rt.go:5.1,6.2 2 0\n"+
			m+"internal/rt/rt.go:7.1,8.2 1 0\n"+
			m+"internal/check/check.go:1.1,2.2 1 1\n"+
			m+"internal/check/check.go:3.1,4.2 1 0\n"+
			m+"internal/check/empty.go:3.1,4.2 0 0\n"+
			m+"internal/empty/empty.go:3.1,4.2 0 0\n",
		"postgres.out", "mode: set\n"+
			m+"internal/rt/rt.go:5.1,6.2 2 7\n"+
			m+"postgres/postgres.go:1.1,2.2 1 1\n"+
			m+"internal/gen/gen.go:1.1,2.2 4 1\n"+
			m+"internal/model/model.go:1.1,2.2 9 0\n"+
			m+"internal/property/property.go:1.1,2.2 9 0\n"+
			m+"postgres/internal/testdb/testdb.go:1.1,2.2 9 0\n"+
			m+"postgres/internal/roundtrip/gen/db.go:1.1,2.2 9 0\n"+
			m+"postgres/internal/rowsecurity/gen/db.go:1.1,2.2 9 0\n",
		"notes.txt", "not a profile")
	base := profiles(t, "core.out", "mode: set\n"+
		m+"internal/rt/rt.go:1.1,2.2 1 1\n"+
		m+"internal/check/check.go:1.1,2.2 1 1\n"+
		m+"internal/check/check.go:3.1,4.2 3 0\n"+
		m+"internal/gen/gen.go:1.1,2.2 4 1\n")

	for _, c := range []struct {
		dirs []string
		want string
	}{
		{[]string{head, base}, table +
			"| `internal/check` | 50.0% | +25.0 | 1 |\n" +
			"| `internal/gen` | 100.0% | = | 0 |\n" +
			"| `internal/rt` | 99.9% | -0.1 | 1 |\n" +
			"| `postgres` | 100.0% | n/a | 0 |\n" +
			"| **Total** | 99.8% | +33.2 | 2 |\n"},
		{[]string{base}, table +
			"| `internal/check` | 25.0% | n/a | 3 |\n" +
			"| `internal/gen` | 100.0% | n/a | 0 |\n" +
			"| `internal/rt` | 100.0% | n/a | 0 |\n" +
			"| **Total** | 66.6% | n/a | 3 |\n"},
		{[]string{profiles(t, "core.out", "mode: set\n")}, table},
	} {
		var b strings.Builder
		if err := run(c.dirs, &b); err != nil {
			t.Fatal(err)
		}
		if b.String() != c.want {
			t.Errorf("got:\n%swant:\n%s", b.String(), c.want)
		}
	}
}

func TestErrors(t *testing.T) {
	good := profiles(t, "a.out", "mode: set\nx/a.go:1.1,2.2 1 1\n")
	empty := profiles(t)
	unreadable := profiles(t)
	if err := os.Mkdir(filepath.Join(unreadable, "a.out"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		dirs []string
		want string
	}{
		{nil, "usage:"},
		{[]string{good, good, good}, "usage:"},
		{[]string{empty}, "no profile (*.out) in " + empty},
		{[]string{good, empty}, "no profile (*.out) in " + empty},
		{[]string{unreadable}, "is a directory"},
		{[]string{"["}, "syntax error in pattern"},
		{[]string{profiles(t, "a.out", "mode: set\nx/a.go:1.1,2.2 1\n")}, `a.out:2: not a line of a profile: "x/a.go:1.1,2.2 1"`},
		{[]string{profiles(t, "a.out", "mode: set\nx/a.go:1.1,2.2 one 1\n")}, "a.out:2: strconv.Atoi"},
	} {
		var b strings.Builder
		err := run(c.dirs, &b)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: got %v, want %q", c.dirs, err, c.want)
		}
		if b.String() != "" {
			t.Errorf("%q: wrote %q", c.dirs, b.String())
		}
	}
}

// TestMain lets the test binary stand in for the command.
func TestMain(m *testing.M) {
	if os.Getenv("SQLOPT_COVERAGE_MAIN") != "" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestCommand(t *testing.T) {
	command := func(dir string) (string, string, int) {
		cmd := exec.Command(os.Args[0], dir)
		cmd.Env = append(os.Environ(), "SQLOPT_COVERAGE_MAIN=1")
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		cmd.Run()
		return stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()
	}
	good, empty := profiles(t, "a.out", "mode: set\n"), profiles(t)
	if stdout, stderr, code := command(good); stdout != table || stderr != "" || code != 0 {
		t.Errorf("got %q, %q, exit code %d", stdout, stderr, code)
	}
	if stdout, stderr, code := command(empty); stdout != "" || stderr != "no profile (*.out) in "+empty+"\n" || code != 1 {
		t.Errorf("got %q, %q, exit code %d", stdout, stderr, code)
	}
}
