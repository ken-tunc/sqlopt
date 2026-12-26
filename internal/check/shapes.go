package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ken-tunc/sqlopt/internal/rt"
)

// shape is one way to use a query.
type shape struct {
	on    []bool
	order []rt.Pick
}

func (s shape) describe(q *rt.Query) string {
	var parts []string
	for i, on := range s.on {
		if on {
			parts = append(parts, q.Frags[i].Name)
		}
	}
	for _, p := range s.order {
		parts = append(parts, "sort by "+q.Frags[p.Frag].Name)
	}
	if len(parts) == 0 {
		return "nothing selected"
	}
	return strings.Join(parts, ", ")
}

// opts returns the @opt fragments, each after the one it depends on.
func opts(q *rt.Query) []int {
	var out []int
	done := make([]bool, len(q.Frags))
	done[0] = true
	var visit func(i int)
	visit = func(i int) {
		if !done[i] {
			done[i] = true
			visit(q.Frags[i].Parent)
			out = append(out, i)
		}
	}
	for i, f := range q.Frags {
		if !f.Sort {
			visit(i)
		}
	}
	return out
}

// every returns all selections, or false if there are more than limit.
func every(q *rt.Query, limit int) ([][]bool, bool) {
	sets := [][]bool{make([]bool, len(q.Frags))}
	for _, i := range opts(q) {
		for _, on := range sets { // the selections made so far
			if p := q.Frags[i].Parent; p == 0 || on[p] {
				with := slices.Clone(on)
				with[i] = true
				sets = append(sets, with)
			}
		}
		if len(sets) > limit {
			return nil, false
		}
	}
	return sets, true
}

// pairs selects nothing, everything, every two fragments, and everything but
// one. Fragments that depend on each other come and go together.
func pairs(q *rt.Query) [][]bool {
	list := opts(q)
	seen := map[string]bool{}
	var sets [][]bool
	add := func(on []bool) {
		key := fmt.Sprint(on)
		if !seen[key] {
			seen[key] = true
			sets = append(sets, on)
		}
	}
	add(make([]bool, len(q.Frags)))
	for _, without := range append([]int{0}, list...) {
		on := make([]bool, len(q.Frags))
		for _, i := range list {
			p := q.Frags[i].Parent
			on[i] = i != without && (p == 0 || on[p])
		}
		add(on)
	}
	for _, a := range list {
		for _, b := range list {
			add(with(q, a, b))
		}
	}
	return sets
}

// with selects the given fragments and what they depend on.
func with(q *rt.Query, frags ...int) []bool {
	on := make([]bool, len(q.Frags))
	for _, i := range frags {
		for ; i != 0; i = q.Frags[i].Parent {
			on[i] = true
		}
	}
	return on
}

// withSort adds sort keys: all that a selection allows, and each one alone in
// both directions.
func withSort(q *rt.Query, sets [][]bool) []shape {
	var out []shape
	for _, on := range sets {
		out = append(out, shape{on: on})
		var all []rt.Pick
		for i, f := range q.Frags {
			if f.Sort && (f.Parent == 0 || on[f.Parent]) {
				all = append(all, rt.Pick{Frag: i})
			}
		}
		if len(all) > 0 {
			out = append(out, shape{on, all})
		}
	}
	for i, f := range q.Frags {
		if f.Sort {
			on := with(q, f.Parent)
			out = append(out, shape{on, []rt.Pick{{Frag: i}}}, shape{on, []rt.Pick{{Frag: i, Desc: true}}})
		}
	}
	return out
}
