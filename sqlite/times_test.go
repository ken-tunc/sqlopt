package sqlite

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

const (
	aTime = "'%Y-%m-%d %H:%M:%f'"
	aDay  = "'%Y-%m-%d'"
)

// TestTimeColumns checks which constraints make a column a time.
func TestTimeColumns(t *testing.T) {
	for _, c := range []struct{ column, want string }{ // want is the format, or an error
		{"at TEXT CHECK (at IS strftime(" + aTime + ", at))", aTime},
		{"at text NOT NULL check(\"AT\"is STRFTIME(" + aTime + ",[At]))", aTime},
		{"`a``b` int, at TEXT, CONSTRAINT c CHECK /* x */ (`at` IS -- y\n strftime(" + aDay + ", at))", aDay},
		{"at TEXT CHECK (at <> '') CHECK (at IS strftime(" + aDay + ", at)) DEFAULT '2026-12-26'", aDay},
		{"at TEXT DEFAULT NULL CHECK (at IS strftime(" + aDay + ", at))", aDay},
		{"at TEXT DEFAULT (strftime(" + aTime + ", 'now')) CHECK (at IS strftime(" + aTime + ", at))", aTime},
		// Other columns stay strings.
		{"at TEXT", ""},
		{"at TEXT -- CHECK (at IS strftime(" + aTime + ", at))\n", ""},
		{"at TEXT /* CHECK (at IS strftime(" + aTime + ", at)) */", ""},
		{"at TEXT DEFAULT 'CHECK (at IS strftime(%Y-%m-%d, at))'", ""},
		{"at TEXT, b TEXT CHECK (b IS strftime(" + aTime + ", b))", ""},
		{"at TEXT, b TEXT CHECK (at IS strftime(" + aTime + ", b))", ""},
		{"at TEXT CHECK (at IS strftime(" + aTime + ", at) OR at = 'x')", ""},
		{"at TEXT CHECK ((at IS strftime(" + aTime + ", at)) OR at = 'x')", ""},
		{"at TEXT CHECK (at IS NOT strftime(" + aTime + ", at))", ""},
		{"at TEXT CHECK (at IS strftime(" + aTime + ", at, '+1 day'))", ""},
		{"at TEXT CHECK (at IS date(at))", ""},
		{"at TEXT CHECK (at IS strftime('%Y', at))", ""},
		{"at TEXT CHECK (at > strftime(" + aTime + ", at))", ""},
		{"at VARCHAR(30) CHECK (at IS strftime(" + aTime + ", at))", ""},
		// Mistakes.
		{"at TEXT CHECK (at = strftime(" + aTime + ", at))", "table t: column at: write IS instead of = in CHECK (at = strftime(...))"},
		{"at TEXT CHECK (at == strftime(" + aDay + ", at))", "write IS instead of == in CHECK (at == strftime(...))"},
		{"at TEXT DEFAULT CURRENT_TIMESTAMP CHECK (at IS strftime(" + aTime + ", at))", "column at: DEFAULT CURRENT_TIMESTAMP does not have the format of its CHECK"},
		{"at TEXT DEFAULT 'x' CHECK (at IS strftime(" + aDay + ", at))", "write DEFAULT (strftime(" + aDay + ", 'now'))"},
		{"at TEXT DEFAULT other CHECK (at IS strftime(" + aDay + ", at))", "column at: cannot check DEFAULT other: "},
	} {
		s, err := (Dialect{}).Open(ctx, "CREATE TABLE t (id int, "+c.column+")")
		if err != nil {
			if !strings.Contains(err.Error(), c.want) || c.want == "" {
				t.Errorf("%s: %v", c.column, err)
			}
			continue
		}
		typ := s.Catalog().Column("t", "at").Type
		goType := map[bool]string{true: "string", false: "time.Time"}[c.want == ""]
		if typ.Time != strings.Trim(c.want, "'") || typ.Go != goType || typ.JSON != (goType == "string" && typ.DB == "text") {
			t.Errorf("%s: %+v", c.column, typ)
		}
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}
}

const times = `CREATE TABLE t (id INTEGER PRIMARY KEY, at TEXT CHECK (at IS strftime(` + aTime + `, at)), day TEXT NOT NULL CHECK (day IS strftime(` + aDay + `, day)), note TEXT, n numeric(10, 2), old timestamp, d date);
CREATE VIEW v AS SELECT at AS seen, max(id, 1) AS n FROM t;
CREATE VIEW w AS SELECT seen FROM v;
CREATE VIEW mixed AS SELECT at FROM t UNION SELECT note FROM t;`

func TestTimeQueries(t *testing.T) {
	s := open(t, times)
	for _, c := range []struct{ sql, want string }{
		{"SELECT at, day FROM t WHERE at > :v AND day = :w", "time.Time time.Time -> time.Time time.Time"},
		{"SELECT seen FROM v WHERE seen > :v", "time.Time -> time.Time"},
		{"SELECT seen FROM w WHERE seen > :v", "time.Time -> time.Time"},
		{"SELECT w.seen FROM w WHERE w.seen > 'x'", "is compared or combined with something else"},
		{"SELECT CAST(max(at) AS TEXT) AS m FROM t", "-> string"},
		{"SELECT CAST(at AS TEXT) AS at FROM mixed", "-> string"},
		{"INSERT INTO t (at, day) VALUES (:v, :w) RETURNING day", "time.Time time.Time -> time.Time"},
		{"SELECT id FROM t WHERE at = :v OR day = :v", ":v is used as a time in the format " + aTime + " and as a time in the format " + aDay + "; use two values"},
		{"SELECT id FROM t WHERE at = :v OR note = :v", ":v is used as a time in the format " + aTime + " and as text; use two values"},
		{"SELECT n FROM t", "column n has type numeric(10, 2), which is not supported; SQLite would store a float and lose digits; declare it as INTEGER"},
		{"SELECT id FROM t WHERE n = :n", ":n has type numeric(10, 2), which is not supported; SQLite would"},
		{"SELECT old FROM t", "column old has type timestamp, which is not supported; declare it as TEXT CHECK (old IS strftime(" + aTime + ", old)) to get a time.Time"},
		{"SELECT d FROM t", "declare it as TEXT CHECK (d IS strftime(" + aDay + ", d)) to get a time.Time"},
	} {
		res, err := read(s, c.sql, nil)
		got := ""
		if err != nil {
			got = err.Error()
		} else {
			for _, v := range res.Values {
				got += v.Type.Go + " "
			}
			got += "->"
			for _, col := range res.Columns {
				got += " " + col.Type.Go
			}
		}
		if got != c.want && (err == nil || !strings.Contains(got, c.want)) {
			t.Errorf("%s\ngot  %s\nwant %s", c.sql, got, c.want)
		}
	}
}

// TestTimeComparisons makes random comparisons. If sqlopt accepts one with a time
// in it, the result must be the same as after converting both sides to the format,
// which is what the comparison is meant to say.
func TestTimeComparisons(t *testing.T) {
	s := open(t, times)
	r := rand.New(rand.NewSource(1))
	pick := func(v ...string) string { return v[r.Intn(len(v))] }
	stamps := []string{"2026-12-26 10:00:00.000", "2026-12-26 10:00:00.001", "2026-12-26 00:00:00.000", "2026-12-25 23:59:59.999"}
	for range 40 {
		if err := s.conn.Exec(fmt.Sprintf("INSERT INTO t (at, day, note) VALUES (%s, '%s', '%s')", pick("NULL", "'"+pick(stamps...)+"'"), pick(stamps...)[:10],
			pick(pick(stamps...), "2026-12-26T00:00:00Z", "2026-12-26 10:00:00", "2026-12-26", "x", ""))); err != nil {
			t.Fatal(err)
		}
	}
	var operand func(depth int) string
	operand = func(depth int) string {
		if depth > 0 && r.Intn(3) == 0 {
			a, b := operand(depth-1), operand(depth-1)
			return pick("("+a+")", "coalesce("+a+", "+b+")", "max("+a+", "+b+")", "min("+a+", "+b+")", "strftime("+pick(aTime, aDay)+", "+a+")",
				"(SELECT max(z.at) FROM t z)", "(SELECT "+a+")", "(SELECT "+a+" AS q WHERE id > 5)", a+" || ''", "datetime("+a+")", "nullif("+a+", "+b+")",
				"+"+a, "(SELECT max("+a+") FILTER (WHERE id > 3) FROM t)", "(SELECT min("+a+") FILTER (WHERE id > 3) || 'x' FROM t)", "CASE WHEN id > 5 THEN "+a+" ELSE "+b+" END")
		}
		return pick("t.at", "at", "at", "day", "note", "'"+pick(stamps...)+"'", "'2026-12-26'", "'2026-12-26T00:00:00Z'", "'2026-12-26 10:00:00'",
			"datetime('2026-12-26 10:00:00')", "unixepoch('2026-12-26')", "NULL")
	}
	accepted, refused := 0, 0
	for range 12000 {
		a, b, c := pick("at", "t.at", "main.t.at", "+at", "(at)", "max(at, NULL)"), operand(2), operand(1)
		if r.Intn(2) == 0 {
			a, b = b, a
		}
		shape := pick("%s = %s", "%s < %s", "%s >= %s", "%s <> %s", "%s IS %s", "%s IS NOT %s", "%s BETWEEN %s AND %s", "%s NOT IN (%s, %s)", "CASE %s WHEN %s THEN id > 9 WHEN %s THEN id > 5 ELSE id > 2 END", "CASE %s WHEN %s THEN CASE id WHEN 1 THEN 0 END WHEN %s THEN id > 5 END", "(%s, 1) < (%s, 2)")
		write := func(before, after string) string {
			args := []any{before + a + after, before + b + after, before + c + after}
			return fmt.Sprintf("SELECT group_concat(id) AS ids FROM t WHERE "+shape, args[:strings.Count(shape, "%s")]...)
		}
		plain := strings.Replace(write("", ""), "group_concat(id)", "id", 1)
		if _, err := read(s, plain, nil); err != nil {
			if !strings.Contains(err.Error(), "a column with times") {
				t.Fatalf("%s: %v", plain, err)
			}
			refused++
			continue
		}
		accepted++
		got, err := s.rows(write("", ""))
		if err != nil {
			t.Fatal(err)
		}
		want, err := s.rows(write("strftime("+aTime+", ", ")"))
		if err != nil {
			t.Fatal(err)
		}
		if got[0][0] != want[0][0] {
			t.Errorf("%s\ngives %v, but as times %v", plain, got[0], want[0])
		}
	}
	if accepted < 300 || refused < 300 {
		t.Errorf("only %d accepted and %d refused", accepted, refused)
	}
	t.Logf("%d accepted, %d refused", accepted, refused)
}
