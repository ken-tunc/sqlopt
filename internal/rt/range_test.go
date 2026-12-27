package rt

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return t
}

// sent returns what SetRange binds, or the error.
func sent[T Element](r Range[T], elem string) string {
	s := New(nil, &Query{Name: "Q", Params: []string{"p"}, Frags: make([]Frag, 1)})
	SetRange(s, 0, r, elem)
	if s.err != nil {
		return s.err.Error()
	}
	return s.args[0].(string)
}

func TestRange(t *testing.T) {
	jan, feb := at("2026-01-31T23:30:00+09:00"), at("2026-02-01T00:10:00.1234569+09:00")
	of := func(a, b time.Time) Range[time.Time] { return NewRange(Including(a), Excluding(b)) }
	open := func(a, b time.Time) Range[time.Time] { return NewRange(Excluding(a), Excluding(b)) }
	i4 := func(a, b Bound[int32]) string { return sent(NewRange(a, b), "int4") }
	i8 := func(a, b Bound[int64]) string { return sent(NewRange(a, b), "int8") }
	num := func(a, b string) string { return sent(NewRange(Including(a), Excluding(b)), "numeric") }
	for _, c := range []struct{ got, want string }{
		{sent(of(jan, feb), "timestamptz"), `["2026-01-31 14:30:00.000000+00","2026-01-31 15:10:00.123456+00")`},
		{sent(of(jan, feb), "timestamp"), `["2026-01-31 23:30:00.000000+00","2026-02-01 00:10:00.123456+00")`},
		{sent(of(jan, feb), "date"), `["2026-01-31 00:00:00.000000+00","2026-02-01 00:00:00.000000+00")`},
		{sent(of(time.Date(-43, 3, 15, 0, 0, 0, 0, time.UTC), time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC)), "date"), `["0044-03-15 00:00:00.000000+00 BC","0001-01-01 00:00:00.000000+00 BC")`},
		{sent(of(time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(12345, 1, 1, 0, 0, 0, 0, time.UTC)), "date"), `["0001-01-01 00:00:00.000000+00","12345-01-01 00:00:00.000000+00")`},
		{i4(Excluding[int32](1), Including[int32](2)), "(1,2]"},
		{i4(Excluding[int32](1), Excluding[int32](3)), "(1,3)"},
		{i4(Including[int32](math.MaxInt32), Including[int32](math.MaxInt32)), "[2147483647,2147483647]"},
		{i4(Including[int32](-1), Unbounded[int32]()), "[-1,)"},
		{i4(Unbounded[int32](), Including[int32](1)), "(,1]"},
		{i4(Unbounded[int32](), Unbounded[int32]()), "(,)"},
		{i4(Unbounded[int32](), Excluding[int32](0)), "(,0)"},
		{i4(Including[int32](0), Unbounded[int32]()), "[0,)"},
		{i4(Including[int32](1), Excluding[int32](2)), "[1,2)"},
		{i8(Including[int64](math.MinInt64), Excluding[int64](math.MaxInt64)), "[-9223372036854775808,9223372036854775807)"},
		{num("-1.50", "+.5"), "[-1.50,+.5)"},
		{num("-Infinity", "-5."), "[-Infinity,-5.)"},
		{num("9", "Infinity"), "[9,Infinity)"},
		{num("Infinity", "NaN"), "[Infinity,NaN)"},
		{sent(NewRange(Excluding("1"), Excluding("2")), "numeric"), "(1,2)"}, // 1.5 is in there
		{sent(NewRange(Including("NaN"), Including("NaN")), "numeric"), "[NaN,NaN]"},
		{sent(open(jan, jan.Add(time.Second)), "timestamp"), `("2026-01-31 23:30:00.000000+00","2026-01-31 23:30:01.000000+00")`},
		{sent(open(jan, jan.Add(time.Second)), "timestamptz"), `("2026-01-31 14:30:00.000000+00","2026-01-31 14:30:01.000000+00")`},
		{sent(Empty[int32](), "int4"), "empty"},
	} {
		if c.got != c.want {
			t.Errorf("got  %s\nwant %s", c.got, c.want)
		}
	}
	for _, c := range []struct{ got, want string }{
		// Nothing that was forgotten may become a range.
		{sent(Range[int32]{}, "int4"), "Q: value of :p: the range or one of its bounds is not set"},
		{i4(Bound[int32]{}, Including[int32](1)), "is not set"},
		{i4(Including[int32](1), Bound[int32]{}), "is not set"},
		{i4(Bound[int32]{}, Unbounded[int32]()), "is not set"},

		// PostgreSQL would make the empty range of these.
		{i4(Including[int32](2), Excluding[int32](2)), "the range [2,2) contains nothing; if that is what you want, use Empty"},
		{i4(Excluding[int32](2), Including[int32](2)), "(2,2] contains nothing"},
		{i4(Excluding[int32](2), Excluding[int32](2)), "(2,2) contains nothing"},
		{i4(Excluding[int32](2), Excluding[int32](3)), "(2,3) contains nothing"},
		{i8(Excluding[int64](-1), Excluding[int64](0)), "(-1,0) contains nothing"},
		{num("1.50", "+01.5"), "contains nothing"},
		{num("0", "-0.0"), "contains nothing"},
		{num("NaN", "NaN"), "contains nothing"},
		{num("Infinity", "Infinity"), "contains nothing"},
		{sent(of(jan, jan.Add(999)), "timestamptz"), "[2026-01-31T23:30:00+09:00,2026-01-31T23:30:00.000000999+09:00) contains nothing"},
		{sent(of(jan, jan.Add(20*time.Minute)), "date"), "contains nothing"},
		{sent(open(jan, feb), "date"), "contains nothing"},
		{sent(open(time.Date(1969, 12, 31, 0, 0, 0, 0, time.UTC), time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)), "date"), "contains nothing"},

		{i4(Including[int32](3), Including[int32](2)), "the range [3,2] ends before it starts"},
		{num("Infinity", "5"), "ends before it starts"},
		{num("NaN", "Infinity"), "ends before it starts"},
		{num("5", "-Infinity"), "ends before it starts"},
		{num("0.1", "0.09"), "ends before it starts"},
		{sent(of(feb, jan), "timestamptz"), "ends before it starts"},
		{sent(of(jan.Add(time.Microsecond), jan), "timestamp"), "ends before it starts"},

		{num("1e3", "2000"), `"1e3" is not a decimal number`},
		{num("1", "2)"), `"2)" is not a decimal number`},
		{num("", "1"), `"" is not a decimal number`},
		{num("1", "."), `"." is not a decimal number`},
		{num("1", "infinity"), `"infinity" is not a decimal number`},
	} {
		if !strings.Contains(c.got, c.want) {
			t.Errorf("got  %s\nwant %s", c.got, c.want)
		}
	}
	s := New(nil, &Query{Params: []string{"p"}, Frags: make([]Frag, 1)})
	SetNullRange[int32](s, 0, nil, "int4")
	if s.args[0] != nil || s.err != nil {
		t.Error(s.args, s.err)
	}
	if SetNullRange(s, 0, new(Empty[int32]()), "int4"); s.args[0] != "empty" {
		t.Error(s.args)
	}
}

func TestRangeParts(t *testing.T) {
	r := NewRange(Including[int32](0), Unbounded[int32]())
	lower, upper, ok := r.Bounds()
	if v, has := lower.Value(); !ok || !has || v != 0 || !lower.Included() || r.IsEmpty() {
		t.Error(r)
	}
	if _, has := upper.Value(); has || upper.Included() {
		t.Error("there is no upper bound")
	}
	if v, has := Excluding[int32](5).Value(); v != 5 || !has || Excluding[int32](5).Included() {
		t.Error(v, has)
	}
	if _, has := (Bound[int32]{}).Value(); has {
		t.Error("a bound that is not set has no value")
	}
	for _, r := range []Range[int32]{{}, Empty[int32](), {lower: Including[int32](1)}, {upper: Including[int32](1)}} {
		if _, _, ok := r.Bounds(); ok {
			t.Errorf("%s has no two bounds", r)
		}
	}
	if !Empty[int32]().IsEmpty() || (Range[int32]{}).IsEmpty() {
		t.Error("only Empty is empty")
	}
	for _, c := range []struct{ got, want string }{
		{r.String(), "[0,)"},
		{Empty[string]().String(), "empty"},
		{Range[string]{}.String(), "(unset,unset)"},
		{NewRange(Excluding("a"), Including("b")).String(), "(a,b]"},
		{NewRange(Including(at("2026-01-02T03:04:05.5Z")), Unbounded[time.Time]()).String(), "[2026-01-02T03:04:05.5Z,)"},
	} {
		if c.got != c.want {
			t.Errorf("got %s, want %s", c.got, c.want)
		}
	}
	if _, err := json.Marshal(struct{ R Range[int32] }{r}); err == nil || !strings.Contains(err.Error(), "no JSON form") {
		t.Error("JSON would lose the bounds", err)
	}
	if _, err := json.Marshal(struct{ B Bound[int32] }{lower}); err == nil || !strings.Contains(err.Error(), "no JSON form") {
		t.Error("JSON would lose the value", err)
	}
}

// got scans a range and shows it, or the error.
func got[T Element](elem string) func(any) string {
	return func(src any) string {
		r := NewRange(Including(*new(T)), Including(*new(T))) // must be overwritten
		if err := ScanRange(&r, elem).Scan(src); err != nil {
			return err.Error()
		}
		show := func(b Bound[T]) Bound[T] { // in UTC, not in the zone of this computer
			if t, ok := any(&b.value).(*time.Time); ok {
				*t = t.UTC()
			}
			return b
		}
		r.lower, r.upper = show(r.lower), show(r.upper)
		return r.String()
	}
}

func TestScanRange(t *testing.T) {
	i4, i8, num := got[int32]("int4"), got[int64]("int8"), got[string]("numeric")
	date, ts, tz := got[time.Time]("date"), got[time.Time]("timestamp"), got[time.Time]("timestamptz")
	for _, c := range []struct{ got, want string }{
		{i4("[1,4)"), "[1,4)"},
		{i4("(-1,2147483647]"), "(-1,2147483647]"},
		{i4("(,)"), "(,)"},
		{i4("empty"), "empty"},
		{i8("[-9223372036854775808,)"), "[-9223372036854775808,)"},
		{num("(-Infinity,NaN]"), "(-Infinity,NaN]"},
		{num("[0.10,Infinity)"), "[0.10,Infinity)"},
		{date("[2026-01-02,12345-03-04)"), "[2026-01-02T00:00:00Z,12345-03-04T00:00:00Z)"},
		{date(`["0044-03-15 BC","0001-01-01 BC")`), "[-0043-03-15T00:00:00Z,0000-01-01T00:00:00Z)"},
		{ts(`["2026-01-02 03:04:05","2026-01-02 03:04:05.6")`), "[2026-01-02T03:04:05Z,2026-01-02T03:04:05.6Z)"},
		{ts(`("2026-01-02 03:04:05.000001",)`), "(2026-01-02T03:04:05.000001Z,)"},
		{tz(`["2026-01-02 03:04:05+00","2026-01-02 03:04:05.123456+09")`), "[2026-01-02T03:04:05Z,2026-01-01T18:04:05.123456Z)"},
		{tz(`["2026-01-02 03:04:05+05:30","2026-01-02 03:04:05-03:30")`), "[2026-01-01T21:34:05Z,2026-01-02T06:34:05Z)"},
		{tz(`["1800-01-01 00:19:32+00:19:32","1800-01-01 00:00:00-01:02:03")`), "[1800-01-01T00:00:00Z,1800-01-01T01:02:03Z)"},
		{tz(`[,"0001-12-31 23:00:00-02 BC")`), "(,0001-01-01T01:00:00Z)"},
	} {
		if c.got != c.want {
			t.Errorf("got  %s\nwant %s", c.got, c.want)
		}
	}
	for _, c := range []struct{ got, want string }{
		{i4("[2147483648,)"), `range "[2147483648,)": strconv.ParseInt`},
		{i8("[1,9223372036854775808)"), "out of range"},
		{i4("[x,)"), "invalid syntax"},
		{num("[1e5,)"), `"1e5" is not a decimal number`},
		{num("[1,x)"), `"x" is not a decimal number`},
		{i4("[1,2"), "unexpected form"},
		{i4("1,2)"), "unexpected form"},
		{i4("[1)"), "unexpected form"},
		{i4("[1,2,3)"), "unexpected form"},
		{i4("{[1,2)}"), "unexpected form"},
		{i4(`["",)`), "unexpected form"},
		{i4(""), "unexpected form"},
		{i4(nil), "range expected as text, got <nil>"},
		{i4([]byte("[1,2)")), "range expected as text, got []uint8"},
		{tz("[-infinity,)"), "time.Time cannot hold the bound -infinity"},
		{date("(,infinity)"), "time.Time cannot hold the bound infinity"},
		// Other settings of DateStyle.
		{date("[01-02-2026,)"), "the bound is not a date in the form of ISO 8601; the session needs DateStyle ISO"},
		{date("[01/02/2026,)"), "DateStyle ISO"},
		{date("[02.01.2026,)"), "DateStyle ISO"},
		{ts(`["Fri Jan 02 03:04:05 2026",)`), "DateStyle ISO"},
		{tz(`["2026-01-02 03:04:05 JST",)`), "DateStyle ISO"},
		{tz(`["01/02/2026 03:04:05 JST",)`), "DateStyle ISO"},
		// The column has another type than when the code was generated.
		{tz(`["2026-01-02 03:04:05",)`), "not a timestamptz"},
		{ts(`["2026-01-02 03:04:05+00",)`), "not a timestamp "},
		{date(`["2026-01-02 03:04:05",)`), "not a date"},
	} {
		if !strings.Contains(c.got, c.want) {
			t.Errorf("got  %s\nwant %s", c.got, c.want)
		}
	}

	old := Empty[int32]()
	null := &old
	if err := ScanNullRange(&null, "int4").Scan("[1,2)"); err != nil || null.String() != "[1,2)" || !old.empty {
		t.Error(null, old, err)
	}
	if err := ScanNullRange(&null, "int4").Scan(nil); err != nil || null != nil {
		t.Error(null, err)
	}
	var now Range[time.Time]
	if err := ScanRange(&now, "timestamptz").Scan(`["2026-01-02 03:04:05+00",)`); err != nil || now.lower.value.Location() != time.Local {
		t.Error("a single timestamptz is in the local zone too", now, err)
	}
	if err := ScanRange(&now, "timestamp").Scan(`["2026-01-02 03:04:05",)`); err != nil || now.lower.value.Location() != time.UTC {
		t.Error("a single timestamp is in UTC too", now, err)
	}
}

// TestRangeRoundTrip reads back what is sent. PostgreSQL prints the same form if
// the session is in UTC, without zeros at the end of a second.
func TestRangeRoundTrip(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	bound := func() Bound[time.Time] {
		v := time.UnixMicro(r.Int63n(1e17) - 7e16).UTC()
		return []Bound[time.Time]{Including(v), Excluding(v), Unbounded[time.Time]()}[r.Intn(3)]
	}
	n := 0
	for range 2000 {
		in := NewRange(bound(), bound())
		text, err := in.text("timestamptz")
		if err != nil {
			continue
		}
		n++
		out, err := parseRange[time.Time](text, "timestamptz")
		if err != nil {
			t.Fatal(text, err)
		}
		out.lower.value, out.upper.value = out.lower.value.UTC(), out.upper.value.UTC()
		if in.String() != out.String() {
			t.Fatalf("%s became %s", in, out)
		}
	}
	if n < 1000 {
		t.Error("too few ranges:", n)
	}
}

func TestRangeLists(t *testing.T) {
	type numbers = []Range[int32]
	one, two := NewRange(Including[int32](1), Excluding[int32](3)), NewRange(Including[int32](5), Unbounded[int32]())
	day := []Range[time.Time]{NewRange(Including(at("2026-01-02T00:00:00Z")), Unbounded[time.Time]())}
	set := func(f func(*State)) any {
		s := New(nil, &Query{Name: "Q", Params: []string{"p"}, Frags: make([]Frag, 1)})
		if f(s); s.err != nil {
			return s.err.Error()
		}
		return s.args[0]
	}
	for _, c := range []struct{ got, want any }{
		{set(func(s *State) { SetMultirange(s, 0, numbers{two, one}, "int4") }), "{[5,),[1,3)}"},
		{set(func(s *State) { SetMultirange(s, 0, numbers{}, "int4") }), "{}"},
		{set(func(s *State) { SetMultirange(s, 0, day, "date") }), `{["2026-01-02 00:00:00.000000+00",)}`},
		{set(func(s *State) { SetMultirange[int32](s, 0, nil, "int4") }), "Q: value of :p: the multirange is nil; if it is to contain nothing, use an empty slice"},
		{set(func(s *State) { SetMultirange(s, 0, numbers{one, {}}, "int4") }), "Q: value of :p, number 2: the range or one of its bounds is not set"},
		{set(func(s *State) { SetNullMultirange[int32](s, 0, nil, "int4") }), nil},
		{set(func(s *State) { SetNullMultirange(s, 0, numbers{one}, "int4") }), "{[1,3)}"},
		{set(func(s *State) { SetRangeArray(s, 0, numbers{one, Empty[int32]()}, "int4") }), `{"[1,3)","empty"}`},
		{set(func(s *State) { SetRangeArray(s, 0, day, "date") }), `{"[\"2026-01-02 00:00:00.000000+00\",)"}`},
		{set(func(s *State) { SetRangeArray[int32](s, 0, nil, "int4") }), "{}"},
		{set(func(s *State) { SetRangeArray(s, 0, numbers{{}}, "int4") }), "Q: value of :p, number 1: the range or one of its bounds is not set"},
		{set(func(s *State) { SetNullRangeArray[int32](s, 0, nil, "int4") }), nil},
		{set(func(s *State) { SetNullRangeArray(s, 0, numbers{}, "int4") }), "{}"},
	} {
		if c.got != c.want {
			t.Errorf("got  %v\nwant %v", c.got, c.want)
		}
	}

	multi := func(src any) string {
		dst := numbers{one}
		if err := ScanMultirange(&dst, "int4").Scan(src); err != nil {
			return err.Error()
		}
		return fmt.Sprintf("%v %t", dst, dst == nil)
	}
	array := func(src any) string {
		dst := numbers{one}
		if err := ScanRangeArray(&dst, "int4").Scan(src); err != nil {
			return err.Error()
		}
		return fmt.Sprintf("%v %t", dst, dst == nil)
	}
	for _, c := range []struct{ got, want string }{
		{multi("{}"), "[] false"},
		{multi(nil), "[] true"},
		{multi("{[1,3)}"), "[[1,3)] false"},
		{multi("{(,3),[5,7],(8,)}"), "[(,3) [5,7] (8,)] false"},
		{array("{}"), "[] false"},
		{array(nil), "[] true"},
		{array(`{"[1,3)",empty,"(,)"}`), "[[1,3) empty (,)] false"},
	} {
		if c.got != c.want {
			t.Errorf("got  %s\nwant %s", c.got, c.want)
		}
	}
	for _, c := range []struct{ got, want string }{
		{multi(int64(1)), "ranges expected as text, got int64"},
		{multi(""), `multirange "": unexpected form`},
		{multi("{"), "unexpected form"},
		{multi("[1,3)"), "unexpected form"},
		{multi("{[1,3)"), "unexpected form"},
		{multi("[1,3)}"), "unexpected form"},
		{multi("{[1,3),}"), "unexpected form"},
		{multi("{,[1,3)}"), "unexpected form"},
		{multi("{[1,3)[5,7)}"), "unexpected form"},
		{multi("{[1,3),x,[5,7)}"), "unexpected form"},
		{multi("{{[1,3)}}"), "unexpected form"},
		{multi("{empty}"), "unexpected form"},
		{multi("{[1)}"), `range "[1)": unexpected form`},
		{multi("{[1,3),[x,)}"), `range "[x,)": strconv.ParseInt`},
		{array(`{"[1,3)",NULL}`), "NULL inside an array is not supported"},
		{array(`{"[1,x)"}`), `range "[1,x)": strconv.ParseInt`},
		{array("[1,3)"), "only arrays with one dimension"},
	} {
		if !strings.Contains(c.got, c.want) {
			t.Errorf("got  %s\nwant %s", c.got, c.want)
		}
	}
	var days []Range[time.Time]
	if err := ScanMultirange(&days, "date").Scan(`{[2026-01-02,2026-01-03),["0044-03-15 BC",)}`); err != nil || len(days) != 2 {
		t.Error(days, err)
	}
}
