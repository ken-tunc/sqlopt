package rt

import (
	"database/sql"
	"fmt"
	"time"
)

// Times that are stored as text all have the same layout, so that they sort and
// compare like times. A layout without a clock is a day.

// SetTime binds v as text. A day is that of v in its own time zone; other times
// are converted to UTC. What the layout does not show is cut off.
func SetTime(s *State, param int, v time.Time, layout string) {
	if layout != time.DateOnly {
		v = v.UTC()
	}
	if y := v.Year(); y < 0 || y > 9999 { // the text would sort in the wrong place
		s.fail(fmt.Errorf("%s: value of :%s: the year %d does not have four digits", s.q.Name, s.q.Params[param], y))
		return
	}
	s.Set(param, v.Format(layout))
}

// SetNullTime is SetTime, but nil is NULL.
func SetNullTime(s *State, param int, v *time.Time, layout string) {
	if v != nil {
		SetTime(s, param, *v, layout)
	}
}

// ScanTime returns a destination for a column with times as text.
func ScanTime(dst *time.Time, layout string) sql.Scanner {
	return scanTime{dst: dst, layout: layout}
}

// ScanNullTime is ScanTime for a column that can be NULL, which becomes nil.
func ScanNullTime(dst **time.Time, layout string) sql.Scanner {
	return scanTime{null: dst, layout: layout}
}

type scanTime struct {
	dst    *time.Time
	null   **time.Time // instead of dst
	layout string
}

func (d scanTime) Scan(src any) error {
	if src == nil && d.null != nil {
		*d.null = nil
		return nil
	}
	text, ok := src.(string)
	if !ok {
		return fmt.Errorf("a time expected as text, got %T", src)
	}
	v, _ := time.Parse(d.layout, text)
	if v.Format(d.layout) != text { // an error, or a form that only Parse accepts
		return fmt.Errorf("%.100q is not a time in the format %q", text, d.layout)
	}
	if d.null != nil {
		*d.null = &v
	} else {
		*d.dst = v
	}
	return nil
}
