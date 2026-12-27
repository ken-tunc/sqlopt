// Package testdoc has a Go type for JSON columns and random values of it, for the
// tests on every database.
package testdoc

import (
	"encoding/json/v2"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"time"
)

// Doc has a field of every kind that JSON documents usually need.
type Doc struct {
	Title  string            `json:"title"`
	Count  int64             `json:"count"`
	Ratio  float64           `json:"ratio"`
	Done   bool              `json:"done"`
	At     time.Time         `json:"at"`
	Tags   []string          `json:"tags"`
	Labels map[string]string `json:"labels"`
	Author *Person           `json:"author"`
	Others []Person          `json:"others"`
	New    string            `json:"new,omitzero"`
}

// Person is a part of a Doc.
type Person struct {
	Name string `json:"name"`
	Age  uint8  `json:"age"`
}

func pick[T any](r *rand.Rand, v ...T) T { return v[r.Intn(len(v))] }

// text returns text that is likely to break quoting, or to look like JSON. It
// has no NUL, which jsonb does not accept.
func text(r *rand.Rand) string {
	parts := []rune(`ab '"\,{}[]():$1?<&` + "\n\t\x01\u2028ü日😀")
	var b strings.Builder
	for range r.Intn(12) {
		b.WriteRune(parts[r.Intn(len(parts))])
	}
	return pick(r, b.String(), "null", "", `\u0041`, "2026-01-02T03:04:05Z")
}

func person(r *rand.Rand) Person { return Person{text(r), uint8(r.Intn(256))} }

// Random returns a document. Slices and maps are never nil, because they come
// back empty.
func Random(r *rand.Rand) Doc {
	d := Doc{
		Title:  text(r),
		Count:  pick(r, math.MinInt64, math.MaxInt64, 0, int64(r.Uint64())),
		Ratio:  pick(r, math.MaxFloat64, math.SmallestNonzeroFloat64, 0, 0.1, r.NormFloat64()),
		Done:   r.Intn(2) == 0,
		At:     time.Unix(r.Int63n(4e9), r.Int63n(1e9)).UTC(),
		Tags:   []string{},
		Labels: map[string]string{},
		Others: []Person{},
		New:    pick(r, "", text(r)),
	}
	for range r.Intn(4) {
		d.Tags = append(d.Tags, text(r))
		d.Labels[text(r)] = text(r)
		d.Others = append(d.Others, person(r))
	}
	if r.Intn(2) == 0 {
		p := person(r)
		d.Author = &p
	}
	return d
}

// Unknown returns the JSON of a random document with one field that Doc does not
// have, somewhere, and how the error describes the field.
func Unknown(r *rand.Rand) (text, field string) {
	d := Random(r)
	d.Count = 0 // a large one would not survive the map below
	d.Author = &Person{}
	d.Others = append(d.Others, person(r))
	data, err := json.Marshal(d)
	if err != nil {
		panic(err)
	}
	var top map[string]any
	if err := json.Unmarshal(data, &top); err != nil {
		panic(err)
	}
	name := pick(r, "extra", "Title", "naME", "") // the case matters
	other := r.Intn(len(d.Others))
	in, within := top, ""
	switch r.Intn(3) {
	case 0:
		in, within = top["author"].(map[string]any), ` within "/author"`
	case 1:
		in, within = top["others"].([]any)[other].(map[string]any), fmt.Sprintf(` within "/others/%d"`, other)
	}
	in[name] = pick[any](r, nil, "", 1.0, []any{})
	if data, err = json.Marshal(top); err != nil {
		panic(err)
	}
	return string(data), fmt.Sprintf("unknown object member name %q%s", name, within)
}

// Wrong are documents that are no Doc, for other reasons, with a part of the error.
var Wrong = [][2]string{
	{`null`, "JSON null"},
	{`[]`, "JSON array"},
	{`"x"`, "JSON string"},
	{`{"title": 1}`, "/title"},
	{`{"count": 9223372036854775808}`, "/count"},
	{`{"others": [{"age": 256}]}`, "/others/0/age"},
}
