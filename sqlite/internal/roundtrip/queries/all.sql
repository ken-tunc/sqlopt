-- name: AddRequired :one
INSERT INTO required (id, a_integer, a_int, a_bigint, a_smallint, a_tinyint, a_text, a_varchar, a_char, a_real, a_double, a_precision, a_float, a_blob, a_boolean, a_bool)
VALUES (:id, :a_integer, :a_int, :a_bigint, :a_smallint, :a_tinyint, :a_text, :a_varchar, :a_char, :a_real, :a_double, :a_precision, :a_float, :a_blob, :a_boolean, :a_bool)
RETURNING *;

-- name: AddOptional :one
INSERT INTO optional (id, a_integer, a_int, a_bigint, a_smallint, a_tinyint, a_text, a_varchar, a_char, a_real, a_double, a_precision, a_float, a_blob, a_boolean, a_bool)
VALUES (:id, :a_integer, :a_int, :a_bigint, :a_smallint, :a_tinyint, :a_text, :a_varchar, :a_char, :a_real, :a_double, :a_precision, :a_float, :a_blob, :a_boolean, :a_bool)
RETURNING *;

-- name: FindRequired :one
SELECT * FROM required
WHERE id = :id
  AND a_integer = :a_integer
  AND a_int = :a_int
  AND a_bigint = :a_bigint
  AND a_smallint = :a_smallint
  AND a_tinyint = :a_tinyint
  AND a_text = :a_text
  AND a_varchar = :a_varchar
  AND a_char = :a_char
  AND a_real = :a_real
  AND a_double = :a_double
  AND a_precision = :a_precision
  AND a_float = :a_float
  AND a_blob = :a_blob
  AND a_boolean = :a_boolean
  AND a_bool = :a_bool;

-- name: Casts :one
SELECT CAST(:a AS INTEGER) AS a, CAST(:b AS TEXT) AS b, CAST(:c AS REAL) AS c, CAST(:d AS BLOB) AS d, CAST(:e AS BOOLEAN) AS e,
  count(*) AS n, EXISTS (SELECT 1 FROM required) AS x;

-- name: CountEmpty :one
SELECT count(*) FILTER (WHERE length(a_blob) = 0) AS n, count(*) FILTER (WHERE a_blob IS NULL) AS nulls FROM optional;

-- name: AddDocument :one
INSERT INTO documents (id, a_json, a_jsonb, other_json, other_jsonb, plain)
VALUES (:id, :a_json, :a_jsonb, :other_json, :other_jsonb, :plain)
RETURNING *;

-- name: PutDocument :one
INSERT INTO documents (id, a_json, a_jsonb) VALUES (:id, :document, :document2)
ON CONFLICT (id) DO UPDATE SET other_json = :other, other_jsonb = excluded.a_jsonb
RETURNING id, a_json AS renamed, other_json, other_jsonb;

-- name: ChangeDocument :exec
UPDATE documents SET
  -- @opt Always
  a_jsonb = :document,
  -- @opt Maybe
  other_jsonb = :other
WHERE id = :id;

-- name: FindDocument :many
SELECT d.id, d.a_jsonb, o.a_json, o.plain FROM documents d LEFT JOIN documents o ON o.id = d.id + 1
WHERE d.a_jsonb = :document
  -- @opt Part
  AND json_extract(d.a_jsonb, '$.title') = CAST(:part AS TEXT)
ORDER BY d.id;

-- name: SetDocumentUnchecked :exec
-- An expression around the value: sqlopt does not see that it is stored.
UPDATE documents SET a_jsonb = CAST(:document AS TEXT) WHERE id = :id;

-- name: GetDocument :one
SELECT a_jsonb FROM documents WHERE id = :id;

-- name: AddTime :one
INSERT INTO times (id, a_time, a_day, other_time, other_day) VALUES (:id, :a_time, :a_day, :other_time, :other_day)
RETURNING *;

-- name: ChangeTime :exec
UPDATE times SET a_time = :a_time, other_day = :other_day WHERE id = :id;

-- name: FindTimes :many
SELECT * FROM times t
WHERE TRUE
  -- @opt From
  AND t.a_time >= :from
  -- @opt Before
  AND t.a_time < :before
  -- @opt Days
  AND t.a_day BETWEEN :first AND :last
  -- @opt Is
  AND t.a_time IN (:at)
ORDER BY
  -- @sort Time
  t.a_time,
  -- @sort Day
  t.a_day,
  t.id;

-- name: Recent :many
SELECT r.at, r.other_day FROM recent r WHERE r.at >= :since ORDER BY r.at DESC;

-- name: AddDefault :one
INSERT INTO times (id, a_time, a_day) VALUES (:id, :a_time, :a_day) RETURNING other_time;

-- name: AddEntry :one
INSERT INTO entries (body, size, day) VALUES (:body, :size, :day) RETURNING id;

-- name: SetBody :exec
UPDATE entries SET body = :body WHERE id = :id;

-- name: DropEntry :exec
DELETE FROM entries WHERE id = :id;

-- name: SearchEntries :many
SELECT e.id, e.body, CAST(snippet(entries_fts, 0, '[', ']', '...', 64) AS TEXT) AS hit
FROM entries e
JOIN entries_fts f ON f.rowid = e.id
WHERE entries_fts MATCH '"' || replace(CAST(:q AS TEXT), '"', '""') || '"'
  -- @opt MinSize
  AND e.size >= :min_size
ORDER BY
  -- @sort Best
  f.rank,
  e.id;

-- name: MatchEntries :many
SELECT f.rowid, f.body, f.size, f.day, f.done, f.rank FROM entries_fts f WHERE entries_fts MATCH :q ORDER BY f.rowid;

-- name: AddNote :exec
INSERT INTO notes (rowid, title, body) VALUES (:id, :title, :body);

-- name: FindNotes :many
SELECT * FROM notes WHERE notes MATCH :q;

-- name: RebuildEntries :exec
INSERT INTO entries_fts (entries_fts) VALUES ('rebuild');
