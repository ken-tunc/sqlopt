package rt

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Drivers hand out ranges as text like ["2026-01-01 00:00:00+00",) or empty.

// Element is a type that a Range can have.
type Element interface {
	int32 | int64 | string | time.Time
}

// Range is a range of PostgreSQL. The zero value is not a range, and using it in a
// query is an error: a forgotten range must not match everything.
type Range[T Element] struct {
	empty        bool
	lower, upper Bound[T]
}

// Bound is one end of a Range. The zero value is not a bound.
type Bound[T Element] struct {
	kind  boundKind
	value T
}

type boundKind uint8

const (
	unset boundKind = iota
	included
	excluded
	unbounded
)

// NewRange returns the range between two bounds.
func NewRange[T Element](lower, upper Bound[T]) Range[T] {
	return Range[T]{lower: lower, upper: upper}
}

// Empty returns the range that contains nothing.
func Empty[T Element]() Range[T] { return Range[T]{empty: true} }

// Including returns a bound that belongs to the range.
func Including[T Element](v T) Bound[T] { return Bound[T]{included, v} }

// Excluding returns a bound that does not belong to the range.
func Excluding[T Element](v T) Bound[T] { return Bound[T]{excluded, v} }

// Unbounded returns the bound of a range that does not end on this side.
func Unbounded[T Element]() Bound[T] { return Bound[T]{kind: unbounded} }

// Bounds returns both bounds. ok is false if there are none, because the range
// is empty.
func (r Range[T]) Bounds() (lower, upper Bound[T], ok bool) {
	return r.lower, r.upper, r.lower.kind != unset && r.upper.kind != unset
}

// IsEmpty reports whether the range contains nothing.
func (r Range[T]) IsEmpty() bool { return r.empty }

// Value returns the value of the bound. ok is false if the range does not end on
// this side.
func (b Bound[T]) Value() (v T, ok bool) { return b.value, b.kind == included || b.kind == excluded }

// Included reports whether the value of the bound belongs to the range.
func (b Bound[T]) Included() bool { return b.kind == included }

// String shows the range for people, for example in a log.
func (r Range[T]) String() string {
	if r.empty {
		return "empty"
	}
	open, end := "(", ")"
	if r.lower.Included() {
		open = "["
	}
	if r.upper.Included() {
		end = "]"
	}
	return open + r.lower.String() + "," + r.upper.String() + end
}

// String shows the value of the bound, or nothing if there is none.
func (b Bound[T]) String() string {
	v, ok := b.Value()
	switch t, isTime := any(v).(time.Time); {
	case b.kind == unset:
		return "unset"
	case !ok:
		return ""
	case isTime:
		return t.Format(time.RFC3339Nano)
	}
	return fmt.Sprint(v)
}

// MarshalJSON always fails. Without it, encoding/json would write {}.
func (r Range[T]) MarshalJSON() ([]byte, error) {
	return nil, errors.New("a range has no JSON form; write the values of its bounds")
}

// MarshalJSON always fails, for the same reason.
func (b Bound[T]) MarshalJSON() ([]byte, error) {
	return nil, errors.New("a bound has no JSON form; write its value")
}

// SetRange binds v. elem is the type of the bounds in PostgreSQL.
func SetRange[T Element](s *State, param int, v Range[T], elem string) {
	text, err := v.text(elem)
	if err != nil {
		s.fail(fmt.Errorf("%s: value of :%s: %w", s.q.Name, s.q.Params[param], err))
		return
	}
	s.Set(param, text)
}

// SetNullRange is SetRange, but nil is NULL.
func SetNullRange[T Element](s *State, param int, v *Range[T], elem string) {
	if v != nil {
		SetRange(s, param, *v, elem)
	}
}

// SetMultirange binds the ranges of a multirange. nil is an error, like a range that
// is not set: every multirange contains the empty one.
func SetMultirange[T Element](s *State, param int, v []Range[T], elem string) {
	if v == nil {
		s.fail(fmt.Errorf("%s: value of :%s: the multirange is nil; if it is to contain nothing, use an empty slice", s.q.Name, s.q.Params[param]))
		return
	}
	setRanges(s, param, v, elem, func(text string) string { return text })
}

// SetNullMultirange is SetMultirange, but nil is NULL.
func SetNullMultirange[T Element](s *State, param int, v []Range[T], elem string) {
	if v != nil {
		SetMultirange(s, param, v, elem)
	}
}

// SetRangeArray binds an array of ranges. nil is an empty array.
func SetRangeArray[T Element](s *State, param int, v []Range[T], elem string) {
	setRanges(s, param, v, elem, func(text string) string { return `"` + quote.Replace(text) + `"` })
}

// SetNullRangeArray is SetRangeArray, but nil is NULL.
func SetNullRangeArray[T Element](s *State, param int, v []Range[T], elem string) {
	if v != nil {
		SetRangeArray(s, param, v, elem)
	}
}

func setRanges[T Element](s *State, param int, v []Range[T], elem string, item func(string) string) {
	items := make([]string, len(v))
	for i, r := range v {
		text, err := r.text(elem)
		if err != nil {
			s.fail(fmt.Errorf("%s: value of :%s, number %d: %w", s.q.Name, s.q.Params[param], i+1, err))
			return
		}
		items[i] = item(text)
	}
	s.Set(param, "{"+strings.Join(items, ",")+"}")
}

// text writes the range for PostgreSQL. A range that turns out to contain nothing
// is an error: PostgreSQL would forget its bounds, and every range contains it.
func (r Range[T]) text(elem string) (string, error) {
	if r.empty {
		return "empty", nil
	}
	if r.lower.kind == unset || r.upper.kind == unset {
		return "", errors.New("the range or one of its bounds is not set")
	}
	lo, from, err := r.lower.encode(elem)
	if err != nil {
		return "", err
	}
	hi, to, err := r.upper.encode(elem)
	if err != nil {
		return "", err
	}
	open, end := "(", ")"
	if r.lower.kind == included {
		open = "["
	}
	if r.upper.kind == included {
		end = "]"
	}
	if r.lower.kind != unbounded && r.upper.kind != unbounded {
		order := cmp.Or(cmp.Compare(from.rank, to.rank), from.n.Cmp(&to.n))
		whole := elem == "int4" || elem == "int8" || elem == "date"
		switch {
		case order > 0:
			return "", fmt.Errorf("the range %s ends before it starts", r)
		case order == 0 && open+end != "[]",
			whole && open+end == "()" && new(big.Rat).Sub(&to.n, &from.n).Cmp(big.NewRat(1, 1)) == 0: // neighbours
			return "", fmt.Errorf("the range %s contains nothing; if that is what you want, use Empty", r)
		}
	}
	return open + lo + "," + hi + end, nil
}

// point is where a bound lies: at n, or before or after all numbers.
type point struct {
	rank int
	n    big.Rat
}

var decimal = regexp.MustCompile(`^[+-]?([0-9]+(\.[0-9]*)?|\.[0-9]+)$`)

// special are the values of numeric that are no numbers, in their order.
var special = map[string]int{"-Infinity": -1, "Infinity": 1, "NaN": 2}

// encode returns the bound as PostgreSQL reads it, whatever the settings of the
// session are.
func (b Bound[T]) encode(elem string) (text string, p point, err error) {
	if b.kind == unbounded {
		return "", p, nil
	}
	switch v := any(b.value).(type) {
	case int32:
		p.n.SetInt64(int64(v))
		return strconv.Itoa(int(v)), p, nil
	case int64:
		p.n.SetInt64(v)
		return strconv.FormatInt(v, 10), p, nil
	case string:
		p.rank = special[v]
		if p.rank == 0 {
			if !decimal.MatchString(v) {
				return "", p, fmt.Errorf("%.100q is not a decimal number", v)
			}
			p.n.SetString(v)
		}
		return v, p, nil
	}
	t := any(b.value).(time.Time)
	if elem == "timestamptz" {
		t = t.UTC()
	}
	year, month, day := t.Date()
	hour, minute, sec := t.Clock()
	micro := t.Nanosecond() / 1000 // PostgreSQL would round, but a single value is cut off
	if elem == "date" {
		hour, minute, sec, micro = 0, 0, 0, 0
	}
	t = time.Date(year, month, day, hour, minute, sec, micro*1000, time.UTC)
	if elem == "date" {
		p.n.SetInt64(t.Unix() / (24 * 60 * 60))
	} else {
		p.n.Add(new(big.Rat).SetInt64(t.Unix()), big.NewRat(int64(micro), 1e6))
	}
	era := ""
	if year <= 0 {
		year, era = 1-year, " BC"
	}
	return fmt.Sprintf(`"%04d-%02d-%02d %02d:%02d:%02d.%06d+00%s"`, year, month, day, hour, minute, sec, micro, era), p, nil
}

// ScanRange returns a destination for a column with ranges. elem is the type of
// the bounds in PostgreSQL.
func ScanRange[T Element](dst *Range[T], elem string) sql.Scanner {
	return scanRange[T]{dst: dst, elem: elem}
}

// ScanNullRange is ScanRange for a column that can be NULL, which becomes nil.
func ScanNullRange[T Element](dst **Range[T], elem string) sql.Scanner {
	return scanRange[T]{null: dst, elem: elem}
}

type scanRange[T Element] struct {
	dst  *Range[T]
	null **Range[T] // instead of dst
	elem string
}

func (d scanRange[T]) Scan(src any) error {
	if src == nil && d.null != nil {
		*d.null = nil
		return nil
	}
	text, ok := src.(string)
	if !ok {
		return fmt.Errorf("range expected as text, got %T", src)
	}
	r, err := parseRange[T](text, d.elem)
	if err != nil {
		return fmt.Errorf("range %.100q: %w", text, err)
	}
	if d.null != nil {
		*d.null = &r
	} else {
		*d.dst = r
	}
	return nil
}

// ScanMultirange returns a destination for a multirange column. NULL becomes nil.
func ScanMultirange[T Element](dst *[]Range[T], elem string) sql.Scanner {
	return scanRanges[T]{dst, elem, splitMultirange}
}

// ScanRangeArray returns a destination for an array of ranges. NULL becomes nil.
func ScanRangeArray[T Element](dst *[]Range[T], elem string) sql.Scanner {
	return scanRanges[T]{dst, elem, splitArray}
}

type scanRanges[T Element] struct {
	dst   *[]Range[T]
	elem  string
	split func(string) ([]string, error)
}

func (d scanRanges[T]) Scan(src any) error {
	*d.dst = nil
	if src == nil {
		return nil
	}
	text, ok := src.(string)
	if !ok {
		return fmt.Errorf("ranges expected as text, got %T", src)
	}
	items, err := d.split(text)
	if err != nil {
		return err
	}
	out := make([]Range[T], len(items))
	for i, s := range items {
		if out[i], err = parseRange[T](s, d.elem); err != nil {
			return fmt.Errorf("range %.100q: %w", s, err)
		}
	}
	*d.dst = out
	return nil
}

var (
	multirangeText  = regexp.MustCompile(`^\{(?:[\[(][^\[\](){}]*[\])](?:,[\[(][^\[\](){}]*[\])])*)?\}$`)
	multirangeRange = regexp.MustCompile(`[\[(][^\[\](){}]*[\])]`)
)

// splitMultirange splits text like {[1,3),[5,)}. No bound contains a bracket.
func splitMultirange(s string) ([]string, error) {
	if !multirangeText.MatchString(s) {
		return nil, fmt.Errorf("multirange %.100q: unexpected form", s)
	}
	return multirangeRange.FindAllString(s, -1), nil
}

var rangeText = regexp.MustCompile(`^([\[(])("[^",]+"|[^",]*),("[^",]+"|[^",]*)([\])])$`)

func parseRange[T Element](s, elem string) (r Range[T], err error) {
	if s == "empty" {
		return Empty[T](), nil
	}
	m := rangeText.FindStringSubmatch(s)
	if m == nil {
		return r, errors.New("unexpected form")
	}
	if r.lower, err = decode[T](m[2], elem, m[1] == "["); err != nil {
		return r, err
	}
	r.upper, err = decode[T](m[3], elem, m[4] == "]")
	return r, err
}

func decode[T Element](s, elem string, in bool) (b Bound[T], err error) {
	if s == "" {
		return Unbounded[T](), nil
	}
	b.kind = excluded
	if in {
		b.kind = included
	}
	s = strings.Trim(s, `"`)
	switch v := any(&b.value).(type) {
	case *int32:
		var n int64
		n, err = strconv.ParseInt(s, 10, 32)
		*v = int32(n)
	case *int64:
		*v, err = strconv.ParseInt(s, 10, 64)
	case *string:
		if *v = s; special[s] == 0 && !decimal.MatchString(s) {
			err = fmt.Errorf("%q is not a decimal number", s)
		}
	case *time.Time:
		*v, err = parseTime(s, elem)
	}
	return b, err
}

// times has the only form of each type that is read. Other settings of DateStyle
// give forms that could be misread, such as 01-02-2026.
var times = map[string]*regexp.Regexp{
	"date":        regexp.MustCompile(`^([0-9]{4,})-([0-9]{2})-([0-9]{2})()()()()()()()( BC)?$`),
	"timestamp":   regexp.MustCompile(`^([0-9]{4,})-([0-9]{2})-([0-9]{2}) ([0-9]{2}):([0-9]{2}):([0-9]{2})(\.[0-9]{1,6})?()()()( BC)?$`),
	"timestamptz": regexp.MustCompile(`^([0-9]{4,})-([0-9]{2})-([0-9]{2}) ([0-9]{2}):([0-9]{2}):([0-9]{2})(\.[0-9]{1,6})?([+-][0-9]{2})(:[0-9]{2})?(:[0-9]{2})?( BC)?$`),
}

func parseTime(s, elem string) (time.Time, error) {
	if s == "infinity" || s == "-infinity" {
		return time.Time{}, fmt.Errorf("time.Time cannot hold the bound %s", s)
	}
	m := times[elem].FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, fmt.Errorf("the bound is not a %s in the form of ISO 8601; the session needs DateStyle ISO", elem)
	}
	number := func(i int) int {
		n, _ := strconv.Atoi(strings.TrimLeft(m[i], ":.")) // the pattern allows digits only, or nothing
		return n
	}
	year := number(1)
	if m[11] != "" {
		year = 1 - year
	}
	m[7] = (m[7] + "0000000")[:7]
	t := time.Date(year, time.Month(number(2)), number(3), number(4), number(5), number(6), number(7)*1000, time.UTC)
	if elem != "timestamptz" {
		return t, nil
	}
	offset := number(8) * 3600
	if rest := number(9)*60 + number(10); m[8][0] == '-' {
		offset -= rest
	} else {
		offset += rest
	}
	return t.Add(-time.Duration(offset) * time.Second).Local(), nil
}
