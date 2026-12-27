package rt

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

type meta struct {
	Lang string           `json:"lang"`
	Tags []string         `json:"tags"`
	More map[string]int64 `json:"more,omitzero"`
}

// shout has its own JSON, with methods on the pointer.
type shout struct{ s string }

func (s *shout) MarshalJSON() ([]byte, error) {
	switch s.s {
	case "":
		return []byte(" null "), nil
	case "bad":
		return nil, errors.New("no words")
	}
	return []byte(`"` + strings.ToUpper(s.s) + `"`), nil
}

func (s *shout) UnmarshalJSON(b []byte) error { s.s = strings.Trim(string(b), `"`); return nil }

func jsonState() *State { return New(nil, &Query{Name: "Q", Params: []string{"a", "b"}}) }

func TestSetJSON(t *testing.T) {
	for _, c := range []struct {
		set  func(*State)
		want any // text of the value
		err  string
	}{
		{func(s *State) { SetJSON(s, 1, meta{Lang: "<ja>"}) }, `{"lang":"<ja>","tags":[]}`, ""},
		{func(s *State) { SetJSON(s, 1, map[string]int{"b": 1, "a": 2, "d": 3, "c": 4, "e": 5}) }, `{"a":2,"b":1,"c":4,"d":3,"e":5}`, ""},
		{func(s *State) { SetJSON(s, 1, shout{"hi"}) }, `"HI"`, ""},
		{func(s *State) { SetJSON(s, 1, shout{}) }, nil, "Q: value of :b: the document is JSON null"},
		{func(s *State) { SetJSON(s, 1, shout{"bad"}) }, nil, "no words"},
		{func(s *State) { SetJSON(s, 1, meta{Lang: "\xff"}) }, nil, "invalid UTF-8"},
		{func(s *State) { SetNullJSON[meta](s, 1, nil) }, nil, ""},
		{func(s *State) { SetNullJSON(s, 1, &meta{Tags: []string{"x"}}) }, `{"lang":"","tags":["x"]}`, ""},
		{func(s *State) { SetNullJSON(s, 1, &shout{}) }, nil, "JSON null"},
	} {
		s := jsonState()
		c.set(s)
		if _, _, err := s.SQL(); s.args[1] != c.want || (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("got %v, %v; want %v, %s", s.args[1], err, c.want, c.err)
		}
	}

	m := meta{Tags: []string{"before"}}
	s := jsonState()
	SetJSON(s, 0, m)
	m.Tags[0] = "after"
	if s.args[0] != `{"lang":"","tags":["before"]}` {
		t.Error("the value changed later: ", s.args[0])
	}
}

func TestScanJSON(t *testing.T) {
	ja := meta{Lang: "ja", Tags: []string{"go"}}
	for _, c := range []struct {
		src  any
		want *meta  // nil for NULL
		err  string // instead
	}{
		{`{"lang": "ja", "tags": ["go"]}`, &ja, ""},
		{[]byte(`{"tags": ["go"], "lang": "ja"}`), &ja, ""},
		{`{}`, &meta{}, ""},
		{nil, nil, ""},
		{"null", nil, "JSON null"},
		{" \t\r\nnull\n", nil, "JSON null"},
		{int64(1), nil, "JSON expected as text, got int64"},
		{"", nil, "EOF"},
		{`{"lang": "ja"} x`, nil, "invalid character 'x'"},
		{`{"lang": 1}`, nil, `within "/lang"`},
		{`{"lang": "ja", "old": 1}`, nil, `unknown object member name "old"`},
		{`{"Lang": "ja"}`, nil, `unknown object member name "Lang"`},
		{`{"lang": "ja", "lang": "en"}`, nil, `duplicate object member name "lang"`},
	} {
		check := func(err error, got *meta, want *meta, wantErr string) {
			t.Helper()
			if (err == nil) != (wantErr == "") || err != nil && !strings.Contains(err.Error(), wantErr) || err == nil && !reflect.DeepEqual(got, want) {
				t.Errorf("%v: got %+v, %v; want %+v, %s", c.src, got, err, want, wantErr)
			}
		}
		null := &meta{Lang: "old"} // must be overwritten
		check(ScanNullJSON(&null).Scan(c.src), null, c.want, c.err)
		v, wantErr := meta{Lang: "old", Tags: []string{"old"}, More: map[string]int64{"old": 1}}, c.err
		if c.src == nil {
			wantErr = "NULL in a column that is never NULL"
		}
		check(ScanJSON(&v).Scan(c.src), &v, c.want, wantErr)
	}
}
