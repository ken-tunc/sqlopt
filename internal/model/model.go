// Package model lets tests compare Go code with the proved Lean model, which
// proofs/Oracle.lean turns into a program. "make model" builds and uses it.
package model

import (
	"bufio"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// Compare runs gen until n cases have been compared, or that share of
// SQLOPT_CASES if it is set, where 100000 stands for all of them. gen
// returns the input for the model and what Go made of the same case; ok is
// false for a case that cannot be compared.
func Compare(t *testing.T, n int, gen func(*rand.Rand) (line, got string, ok bool)) {
	bin := os.Getenv("SQLOPT_ORACLE")
	if bin == "" {
		t.Skip("SQLOPT_ORACLE is not set; see make model")
	}
	if s := os.Getenv("SQLOPT_CASES"); s != "" {
		all, err := strconv.Atoi(s)
		if n = int(float64(all) * float64(n) / 100000); err != nil || n < 4 {
			t.Fatalf("SQLOPT_CASES must be a larger number, got %q", s)
		}
	}
	for shard := 0; shard < 4; shard++ {
		t.Run(fmt.Sprint(shard), func(t *testing.T) {
			t.Parallel()
			compare(t, bin, rand.New(rand.NewSource(int64(shard)+1)), n/4, gen)
		})
	}
}

func compare(t *testing.T, bin string, r *rand.Rand, n int, gen func(*rand.Rand) (string, string, bool)) {
	cmd := exec.Command(bin)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer in.Close()
	w, sc := bufio.NewWriter(in), bufio.NewScanner(out)
	sc.Buffer(nil, 1<<20)
	const batch = 200
	for done := 0; done < n; done += batch {
		var lines, want []string
		for len(lines) < batch {
			if line, got, ok := gen(r); ok {
				lines, want = append(lines, line), append(want, got)
			}
		}
		w.WriteString(strings.Join(lines, "\n") + "\n")
		w.Flush()
		for i := range lines {
			if !sc.Scan() {
				t.Fatalf("model stopped: %v", sc.Err())
			}
			if sc.Text() != want[i] {
				t.Fatalf("case  %s\nGo    %s\nmodel %s", lines[i], want[i], sc.Text())
			}
		}
	}
}
