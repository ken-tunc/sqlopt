// Command mutate breaks a package in one place at a time and runs its tests.
// A change that no test notices is a survivor: a missing test, or code that
// does nothing. It uses the standard library only.
//
//	go run ./internal/mutate [-equivalent file] [-only text] ./internal/query ...
//
// Survivors that behave exactly like the original are listed in the file, one
// per line, with the reason. An unlisted survivor, or a line that is no longer
// true, makes the command fail.
//
// All changes are compiled into one test binary; an environment variable
// switches one of them on. That makes a run take as long as the tests do.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	variable = "SQLOPT_MUTANT"
	// A broken loop can allocate without end.
	limit = `ulimit -v 4000000; exec "$@"`
)

func main() {
	listed := flag.String("equivalent", "", "file with the accepted survivors")
	jobs := flag.Int("j", runtime.NumCPU(), "parallel test runs")
	only := flag.String("only", "", "try only the mutants whose name contains this text")
	flag.Parse()
	ok, err := run(flag.Args(), *listed, *only, *jobs)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	if err != nil || !ok {
		os.Exit(1)
	}
}

func run(pkgs []string, listed, only string, jobs int) (bool, error) {
	accepted, err := readList(listed)
	if err != nil {
		return false, err
	}
	maps.DeleteFunc(accepted, func(id, _ string) bool { return !strings.Contains(id, only) })
	total, survivors, ok := 0, 0, true
	for _, pkg := range pkgs {
		ms, survived, err := test(pkg, only, jobs)
		if err != nil {
			return false, fmt.Errorf("%s: %w", pkg, err)
		}
		for i, m := range ms {
			if !strings.Contains(m.id, only) {
				continue
			}
			total++
			_, known := accepted[m.id]
			if survived[i] {
				survivors++
				delete(accepted, m.id)
				if !known {
					ok = false
					fmt.Printf("survived  %s\n          %s\n", m.pos, m.id)
				}
			}
		}
	}
	for id := range accepted {
		ok = false
		fmt.Printf("listed as equivalent, but noticed by a test or gone:\n          %s\n", id)
	}
	fmt.Printf("%d mutants, %d noticed, %d survived\n", total, total-survivors, survivors)
	return ok, nil
}

// test returns the mutants of a package and which of them survived.
func test(pkg, only string, jobs int) ([]mutant, []bool, error) {
	tmp, err := os.MkdirTemp("", "mutate")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tmp)
	dir, err := filepath.Abs(pkg)
	if err != nil {
		return nil, nil, err
	}
	ms, files, err := mutatePackage(dir)
	if err != nil {
		return nil, nil, err
	}
	replace := map[string]string{}
	for name, src := range files {
		f := filepath.Join(tmp, name)
		if err := os.WriteFile(f, src, 0o644); err != nil {
			return nil, nil, err
		}
		replace[filepath.Join(dir, name)] = f
	}
	js, err := json.Marshal(map[string]any{"Replace": replace})
	if err != nil {
		return nil, nil, err
	}
	overlay, bin := filepath.Join(tmp, "overlay.json"), filepath.Join(tmp, "test.bin")
	if err := os.WriteFile(overlay, js, 0o644); err != nil {
		return nil, nil, err
	}
	if out, err := exec.Command("go", "test", "-c", "-vet=off", "-overlay", overlay, "-o", bin, pkg).CombinedOutput(); err != nil {
		return nil, nil, fmt.Errorf("%w\n%s", err, out)
	}
	try := func(id int, timeout time.Duration) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, "sh", "-c", limit, "sh", bin, "-test.short", "-test.failfast")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%d", variable, id))
		return cmd.CombinedOutput()
	}
	start := time.Now()
	if out, err := try(0, time.Minute); err != nil {
		return nil, nil, fmt.Errorf("the tests fail without any change: %w\n%s", err, out)
	}
	timeout := time.Second + 10*time.Since(start) // then it is a loop, which counts as noticed

	survived := make([]bool, len(ms))
	work := make(chan int)
	var wg sync.WaitGroup
	for range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				_, err := try(i+1, timeout)
				survived[i] = err == nil
			}
		}()
	}
	for i, m := range ms {
		if strings.Contains(m.id, only) {
			work <- i
		}
	}
	close(work)
	wg.Wait()
	return ms, survived, nil
}

func readList(file string) (map[string]string, error) {
	list := map[string]string{}
	if file == "" {
		return list, nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	for i, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		id, why, ok := strings.Cut(l, " # ")
		if !ok {
			return nil, fmt.Errorf("%s:%d: no reason given after \" # \"", file, i+1)
		}
		list[strings.TrimSpace(id)] = why
	}
	return list, nil
}
