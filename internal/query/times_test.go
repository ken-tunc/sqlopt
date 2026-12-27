package query

import (
	"slices"
	"strings"
	"testing"
)

func TestTimeComparisons(t *testing.T) {
	columns := map[string]string{"a": "id at day note", "b": "id at", "c": "id at"}
	has := func(table, column string) bool { return slices.Contains(strings.Fields(columns[table]), column) }
	format := func(table, column string) string {
		if !has(table, column) {
			t.Errorf("no column %s.%s", table, column)
		}
		if table == "c" { // ordinary text
			return ""
		}
		return map[string]string{"at": "%Y-%m-%d %H:%M:%f", "day": "%Y-%m-%d"}[column]
	}
	const time, day = "strftime('%Y-%m-%d %H:%M:%f', note)", "strftime('%Y-%m-%d', note)"
	good := func(sql ...string) []string { return sql }
	check := func(sql string) error {
		q := mustLite(t, sql)
		return q.TimeComparisons(has, format, func(p int) string {
			return map[string]string{"v": "%Y-%m-%d %H:%M:%f", "w": "%Y-%m-%d %H:%M:%f", "d": "%Y-%m-%d"}[q.Params[p]]
		})
	}
	for _, cond := range good(
		"at = :v", ":v < at", "day = :d", "at IN ()", "at = max(NULL, at)", "at = max(at, NULL)", "id || a.at = 'x'", "at IN () AND id = 1", "a.at = +at", "note = :s", "max(at) FILTER (WHERE id > 1) || 'x' = 'a'", "max(at) OVER (ORDER BY id) || 'x' = 'a'", "at >= '2026-12-26 10:00:00.000'", "day <> '2026-12-26'", "at = "+time, time+" = at", "day = "+day,
		"at IS NULL", "at IS NOT NULL", "at NOTNULL", "at IS :v", "at IS NOT DISTINCT FROM :v", "NOT at = :v", "a.at = (at)",
		"at BETWEEN :v AND :w", "at NOT BETWEEN "+time+" AND at", "at IN (:v, at, NULL)", "at NOT IN (SELECT b.at FROM b)", "at IN (SELECT DISTINCT at FROM b)",
		"at = (SELECT max(b.at) AS m FROM b)", "at = (SELECT max(b.at) FILTER (WHERE b.id > 1) FROM b)", "at = (SELECT at FROM b UNION SELECT b.at FROM b)", "at > coalesce(at, "+time+")", "max(at, "+time+") > at",
		"at = max(:v, at)", "at = max(at, :v)", "(at, id) < ("+time+", 1)", "at LIKE '2026%'", "at = :v COLLATE NOCASE", "at COLLATE BINARY = :v",
		"id = 1", "note = 'x'", "note = '2026-12-26'", "note > day || ''", "day || 'x' = note", "strftime('%Y', at) = '2026'", "CAST(at AS TEXT) = 'x'",
		"CASE at WHEN :v THEN 1 ELSE at END", "CASE WHEN at = :v THEN 1 END", "(id, note) = (SELECT 1, 'x')", "length(at) = 23", "(at) || (note) = 'x'", "note = (at) || (note)", "EXISTS (SELECT at FROM b)", "CASE at WHEN :v THEN CASE note WHEN 'x' THEN 1 END END", "max(at) || 'x' = 'a'", "at IN (SELECT ALL at FROM b)", "coalesce(note, '2026-12-26') = 'x'", "note = max('a', '2026-12-26')",
		"CASE at WHEN :v THEN 1 END = CASE note WHEN 'x' THEN 1 END",
	) {
		if err := check("SELECT 1 FROM a WHERE " + cond); err != nil {
			t.Errorf("%s: %v", cond, err)
		}
	}
	for _, cond := range good(
		"at = :s", "at = :d", "max(NULL, at) = 'x'", "(at, id) > (:s, 1)", "at > coalesce(:s, at)", "main.a.at = 'x'", "+at = 'x'", "at = max(at) OVER (ORDER BY id) || 'x'", "max(at) FILTER (WHERE id > 1) || 'x' = at",
		"max(at) OVER w = 'x'", "max(at) FILTER (WHERE id > 1) OVER (ORDER BY id) = 'x'", "at = max(at) OVER w || 'x'",
		"at = '2026-12-26'", "at = '2026-12-26T10:00:00.000'", "at = '2026-12-26 10:00:00,000'", "at = '2026-12-26 10:00:00'", "day = '2026-02-30'", "at = 'x'", "at = 1", "at=-1", "at == 1", "1 = at", "1 <= a.at",
		"at = day", "at = note", "at = "+day, "day = "+time, "at > datetime('now')", "datetime('now') < at", "at < CURRENT_TIMESTAMP", "at = strftime('%s', 'now')", "at = strftime(note, 'now')", "at = strftime('%Y-%m-%d %H:%M:%f', note) || 'x'",
		"at IS 1", "at IS NOT note", "at IS DISTINCT FROM note", "at BETWEEN 1 AND :v", "at BETWEEN :v AND 1", "at NOT BETWEEN :v AND note", "1 BETWEEN at AND :v",
		"at IN (:v, 1)", "at NOT IN (1, :v)", "at COLLATE NOCASE IN (1)", "at IN (SELECT note FROM a)", "at IN (SELECT at FROM b UNION SELECT note FROM a)", "at IN (SELECT note FROM a UNION SELECT at FROM b)",
		"note IN (SELECT at FROM b)", "max(at) = note", "max(at) OVER (ORDER BY id) = note", "(at) = note", "((at)) = (note)",
		"(id, at) < (1, note)", "(id, at) = (SELECT 1, 'x')", "(SELECT 1, 'x') = (id, at)", "(SELECT at FROM b LIMIT 1) = 1",
		"coalesce(at, note) = :v", "coalesce(at, day) = :v", "max(:v, at, 1) = 2", "ifnull(:v, at) = 1", "nullif(at, '') = :v", "note = coalesce(:v, at)",
		"CASE at WHEN 'x' THEN 1 END", "CASE at WHEN :v THEN 1 WHEN note THEN 2 END", "CASE at WHEN :v THEN CASE id WHEN 1 THEN 2 END WHEN note THEN 3 END", "CASE WHEN at = 1 THEN 1 END", "id = 1 AND at = 1 OR id = 2", "id = CASE WHEN id THEN at = 1 END", "at = CASE WHEN id THEN at END",
		"EXISTS (SELECT 1 FROM b WHERE b.at > a.note)", "id = at = :v", "(at = 1)", "(1 = at)", "note = max("+time+", at)", "at = strftime('%Y-%m-%d %H:%M:%f' || 'x', note)",
	) {
		if err := check("SELECT 1 FROM a WHERE " + cond); err == nil || !strings.Contains(err.Error(), "q.sql:2: Q: a column with times in the format '%Y-%m-%d") {
			t.Errorf("%s: %v", cond, err)
		}
	}
	for sql, want := range map[string]string{
		"UPDATE a SET at = :v WHERE id = :id":                                                                     "",
		"UPDATE a SET id = 1, at = CURRENT_TIMESTAMP WHERE id = :id":                                              "'%Y-%m-%d %H:%M:%f', ...",
		"UPDATE a SET day = at WHERE id = :id":                                                                    "'%Y-%m-%d', ...",
		"SELECT at > 1 FROM a":                                                                                    "'%Y-%m-%d %H:%M:%f', ...",
		"SELECT 1 FROM a JOIN b ON a.day = b.at":                                                                  "'%Y-%m-%d', ...",
		"SELECT 1 FROM a JOIN b ON a.at = b.at ORDER BY a.at DESC":                                                "",
		"SELECT max(at) FROM a GROUP BY id HAVING 'x' < max(at)":                                                  "'%Y-%m-%d %H:%M:%f', ...",
		"INSERT INTO a (id, at) VALUES (1, :v) ON CONFLICT (id) DO UPDATE SET at = excluded.at":                   "",
		"INSERT INTO a (id, at) VALUES (1, :v) ON CONFLICT (id) DO UPDATE SET at = excluded.note":                 "'%Y-%m-%d %H:%M:%f', ...",
		"INSERT INTO a (id, at) VALUES (1, :v) ON CONFLICT (id) DO UPDATE SET day = at":                           "'%Y-%m-%d', ...",
		"INSERT INTO a (id, at) VALUES (1, :v) ON CONFLICT (id) DO UPDATE SET note = day || 'x'":                  "",
		"INSERT INTO a (id, at) VALUES (1, :v) RETURNING at > 1":                                                  "'%Y-%m-%d %H:%M:%f', ...",
		"INSERT INTO a (id, at) SELECT b.id, b.at FROM b WHERE b.at > 1":                                          "'%Y-%m-%d %H:%M:%f', ...",
		"INSERT INTO a (id) SELECT id FROM c WHERE at > 'x' ON CONFLICT (id) DO UPDATE SET id = 1":                "",
		"INSERT INTO a (id) VALUES (1) ON CONFLICT (id) DO UPDATE SET at = CURRENT_TIMESTAMP":                     "'%Y-%m-%d %H:%M:%f', ...",
		"INSERT INTO b (id) SELECT id FROM a WHERE day = '2026-12-26' AND at > :v":                                "",
		"INSERT INTO c (id, at) SELECT id, at FROM a WHERE at > 'x'":                                              "'%Y-%m-%d %H:%M:%f', ...",
		"INSERT INTO a (id, at) SELECT id, :v FROM c WHERE at > 'x'":                                              "",
		"INSERT INTO a (id) SELECT id FROM c WHERE at > 'x' ON CONFLICT (id) DO UPDATE SET id = 1 WHERE at > 'x'": "'%Y-%m-%d %H:%M:%f', ...",
		"INSERT INTO a (id) SELECT id FROM c WHERE at > 'x' RETURNING at > 'x'":                                   "'%Y-%m-%d %H:%M:%f', ...",
		"SELECT 1 FROM a ORDER BY max":                                                                            "",
		"INSERT INTO a (id, at) VALUES (1, :v) ON CONFLICT (id) DO UPDATE SET id = 1":                             "",
		"VALUES (max(1, 2))":                                       "",
		"SELECT 1 FROM a WHERE at = :v LIMIT 1":                    "",
		"SELECT 1 FROM a WHERE at = :v GROUP BY at HAVING :v = at": "",
	} {
		if err := check(sql); (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), "write strftime("+want) {
			t.Errorf("%s: %v", sql, err)
		}
	}
}

func mustLite(t *testing.T, sql string) *Query {
	t.Helper()
	qs, err := Parse("q.sql", "-- name: Q :many\n"+sql, Options{Lex: LexOptions{Backticks: true, Brackets: true, QuestionParams: true, FoldQuoted: true, BareColumns: true}})
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return qs[0]
}
