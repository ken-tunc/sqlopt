package rt

import (
	"strings"
	"testing"
	"time"
)

const millis = "2006-01-02 15:04:05.000"

func TestSetTime(t *testing.T) {
	zone := time.FixedZone("", 9*3600)
	early := time.Date(2026, 12, 26, 8, 0, 0, 1999999, zone)
	for _, c := range []struct {
		v      time.Time
		layout string
		want   any
		err    string
	}{
		{early, millis, "2026-12-25 23:00:00.001", ""},
		{early, time.DateOnly, "2026-12-26", ""},
		{time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC), millis, "0000-01-01 00:00:00.000", ""},
		{time.Date(9999, 12, 31, 0, 0, 0, 0, zone), time.DateOnly, "9999-12-31", ""},
		{time.Date(0, 1, 1, 0, 0, 0, 0, zone), millis, nil, "Q: value of :b: the year -1 does not have four digits"},
		{time.Date(10000, 1, 1, 0, 0, 0, 0, zone), time.DateOnly, nil, "year 10000"},
	} {
		for _, set := range []func(*State){
			func(s *State) { SetTime(s, 1, c.v, c.layout) },
			func(s *State) { SetNullTime(s, 1, &c.v, c.layout) },
		} {
			s := jsonState()
			set(s)
			if _, _, err := s.SQL(); s.args[1] != c.want || (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) {
				t.Errorf("%v: got %v, %v; want %v, %s", c.v, s.args[1], err, c.want, c.err)
			}
		}
	}
	s := jsonState()
	if SetNullTime(s, 1, nil, millis); s.args[1] != nil {
		t.Error("nil is not NULL")
	}
}

func TestScanTime(t *testing.T) {
	for _, c := range []struct {
		src    any
		layout string
		want   time.Time
		err    string
	}{
		{"2026-12-26 10:00:00.120", millis, time.Date(2026, 12, 26, 10, 0, 0, 120e6, time.UTC), ""},
		{"2026-12-26", time.DateOnly, time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC), ""},
		{nil, millis, time.Time{}, "got <nil>"},
		{int64(1), millis, time.Time{}, "a time expected as text, got int64"},
		{time.Now(), millis, time.Time{}, "got time.Time"},
		{"2026-12-26 10:00:00", millis, time.Time{}, `"2026-12-26 10:00:00" is not a time in the format "2006-01-02 15:04:05.000"`},
		{"2026-12-26 10:00:00,120", millis, time.Time{}, "is not a time"},
		{"2026-12-26 9:00:00.120", millis, time.Time{}, "is not a time"},
		{"2026-02-30", time.DateOnly, time.Time{}, "is not a time"},
		{"", time.DateOnly, time.Time{}, "is not a time"},
	} {
		old := time.Unix(1, 0)
		v, null := old, &old
		for i, err := range []error{ScanTime(&v, c.layout).Scan(c.src), ScanNullTime(&null, c.layout).Scan(c.src)} {
			if c.src == nil && i == 1 {
				if null != nil || err != nil {
					t.Error("NULL is not nil", err)
				}
				continue
			}
			got := v
			if i == 1 {
				got = *null
			}
			if (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) || err == nil && got != c.want {
				t.Errorf("%v: got %v, %v; want %v, %s", c.src, got, err, c.want, c.err)
			}
		}
	}
}
