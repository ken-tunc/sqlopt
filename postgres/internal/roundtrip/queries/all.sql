-- name: AddRequired :one
INSERT INTO required (id, a_int2, a_int4, a_int8, a_float4, a_float8, a_bool, a_text, a_varchar, a_char, a_citext, a_name, a_numeric, a_uuid, a_timestamptz, a_timestamp, a_date, a_bytea, a_json, a_jsonb, a_mood, a_small)
VALUES (:id, :a_int2, :a_int4, :a_int8, :a_float4, :a_float8, :a_bool, :a_text, :a_varchar, :a_char, :a_citext, :a_name, :a_numeric, :a_uuid, :a_timestamptz, :a_timestamp, :a_date, :a_bytea, :a_json, :a_jsonb, :a_mood, :a_small)
RETURNING *;

-- name: FindRequired :one
SELECT * FROM required
WHERE id = :id
  AND a_int2 = :a_int2
  AND a_int4 = :a_int4
  AND a_int8 = :a_int8
  AND a_float4 = :a_float4
  AND a_float8 = :a_float8
  AND a_bool = :a_bool
  AND a_text = :a_text
  AND a_varchar = :a_varchar
  AND a_char = :a_char
  AND a_citext = :a_citext
  AND a_name = :a_name
  AND a_numeric = :a_numeric
  AND a_uuid = :a_uuid
  AND a_timestamptz = :a_timestamptz
  AND a_timestamp = :a_timestamp
  AND a_date = :a_date
  AND a_bytea = :a_bytea
  AND a_jsonb = :a_jsonb
  AND a_mood = :a_mood
  AND a_small = :a_small;

-- name: AddOptional :one
INSERT INTO optional (id, a_int2, a_int4, a_int8, a_float4, a_float8, a_bool, a_text, a_varchar, a_char, a_citext, a_name, a_numeric, a_uuid, a_timestamptz, a_timestamp, a_date, a_bytea, a_json, a_jsonb, a_mood, a_small)
VALUES (:id, :a_int2, :a_int4, :a_int8, :a_float4, :a_float8, :a_bool, :a_text, :a_varchar, :a_char, :a_citext, :a_name, :a_numeric, :a_uuid, :a_timestamptz, :a_timestamp, :a_date, :a_bytea, :a_json, :a_jsonb, :a_mood, :a_small)
RETURNING *;

-- name: AddRequiredList :one
INSERT INTO required_lists (id, a_int2, a_int4, a_int8, a_float4, a_float8, a_bool, a_text, a_varchar, a_char, a_citext, a_name, a_numeric, a_uuid, a_mood, a_small)
VALUES (:id, :a_int2, :a_int4, :a_int8, :a_float4, :a_float8, :a_bool, :a_text, :a_varchar, :a_char, :a_citext, :a_name, :a_numeric, :a_uuid, :a_mood, :a_small)
RETURNING *;

-- name: FindRequiredList :one
SELECT * FROM required_lists
WHERE id = :id
  AND a_int2 = :a_int2
  AND a_int4 = :a_int4
  AND a_int8 = :a_int8
  AND a_float4 = :a_float4
  AND a_float8 = :a_float8
  AND a_bool = :a_bool
  AND a_text = :a_text
  AND a_varchar = :a_varchar
  AND a_char = :a_char
  AND a_citext = :a_citext
  AND a_name = :a_name
  AND a_numeric = :a_numeric
  AND a_uuid = :a_uuid
  AND a_mood = :a_mood
  AND a_small = :a_small;

-- name: AddOptionalList :one
INSERT INTO optional_lists (id, a_int2, a_int4, a_int8, a_float4, a_float8, a_bool, a_text, a_varchar, a_char, a_citext, a_name, a_numeric, a_uuid, a_mood, a_small)
VALUES (:id, :a_int2, :a_int4, :a_int8, :a_float4, :a_float8, :a_bool, :a_text, :a_varchar, :a_char, :a_citext, :a_name, :a_numeric, :a_uuid, :a_mood, :a_small)
RETURNING *;

-- name: AddDocument :one
INSERT INTO documents (id, a_json, a_jsonb, other_json, other_jsonb, plain)
VALUES (:id, :a_json, :a_jsonb, :other_json, :other_jsonb, :plain)
RETURNING *;

-- name: PutDocument :one
INSERT INTO documents (id, a_json, a_jsonb) VALUES (:id, :document, :document2::text::jsonb)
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
  AND d.a_jsonb @> :part
ORDER BY d.id;

-- name: SetDocumentUnchecked :exec
-- An expression around the value: sqlopt does not see that it is stored.
UPDATE documents SET a_jsonb = (SELECT :document::jsonb) WHERE id = :id;

-- name: GetDocument :one
SELECT a_jsonb FROM documents WHERE id = :id;

-- name: AddRange :one
INSERT INTO ranges (id, a_tstzrange, a_tsrange, a_daterange, a_int4range, a_int8range, a_numrange, other_tstzrange, other_tsrange, other_daterange, other_int4range, other_int8range, other_numrange)
VALUES (:id, :a_tstzrange, :a_tsrange, :a_daterange, :a_int4range, :a_int8range, :a_numrange, :other_tstzrange, :other_tsrange, :other_daterange, :other_int4range, :other_int8range, :other_numrange)
RETURNING *;

-- name: FindRange :one
SELECT * FROM ranges
WHERE id = :id
  AND a_tstzrange = :a_tstzrange
  AND a_tsrange = :a_tsrange
  AND a_daterange = :a_daterange
  AND a_int4range = :a_int4range
  AND a_int8range = :a_int8range
  AND a_numrange = :a_numrange;

-- name: DescribeRange :one
-- What PostgreSQL itself says about the stored ranges.
SELECT lower(a_tstzrange) AS tstz_lower, upper(a_tstzrange) AS tstz_upper, lower_inc(a_tstzrange) AS tstz_lower_inc, upper_inc(a_tstzrange) AS tstz_upper_inc, isempty(a_tstzrange) AS tstz_empty,
  lower(a_tsrange) AS ts_lower, upper(a_tsrange) AS ts_upper, lower_inc(a_tsrange) AS ts_lower_inc, upper_inc(a_tsrange) AS ts_upper_inc, isempty(a_tsrange) AS ts_empty,
  lower(a_daterange) AS date_lower, upper(a_daterange) AS date_upper, lower_inc(a_daterange) AS date_lower_inc, upper_inc(a_daterange) AS date_upper_inc, isempty(a_daterange) AS date_empty,
  lower(a_int4range) AS int4_lower, upper(a_int4range) AS int4_upper, lower_inc(a_int4range) AS int4_lower_inc, upper_inc(a_int4range) AS int4_upper_inc, isempty(a_int4range) AS int4_empty,
  lower(a_int8range) AS int8_lower, upper(a_int8range) AS int8_upper, lower_inc(a_int8range) AS int8_lower_inc, upper_inc(a_int8range) AS int8_upper_inc, isempty(a_int8range) AS int8_empty,
  lower(a_numrange) AS num_lower, upper(a_numrange) AS num_upper, lower_inc(a_numrange) AS num_lower_inc, upper_inc(a_numrange) AS num_upper_inc, isempty(a_numrange) AS num_empty
FROM ranges WHERE id = :id;

-- name: Covering :many
-- A point needs a cast: without one, PostgreSQL takes it for a range.
SELECT r.id, o.other_daterange AS next, o.a_int4range AS numbers FROM ranges r LEFT JOIN ranges o ON o.id = r.id + 1
WHERE r.a_tstzrange @> :at::timestamptz
  -- @opt Around
  AND r.a_tstzrange @> :part
ORDER BY r.id;

-- name: BoundOf :one
-- The same moment as a value of its own and as a bound.
SELECT :at::timestamptz = lower(:range::tstzrange) AS tstz, :clock::timestamp = lower(:ts_range::tsrange) AS ts, :day::date = lower(:date_range::daterange) AS date;

-- name: ReadRange :one
-- Bounds that Go cannot make.
SELECT :tstz::text::tstzrange AS tstz, :ts::text::tsrange AS ts, :date::text::daterange AS date, :num::text::numrange AS num;

-- name: AddRangeList :one
INSERT INTO range_lists (id, m_tstz, m_ts, m_date, m_int4, m_int8, m_num, l_tstz, l_ts, l_date, l_int4, l_int8, l_num, other_multi, other_list)
VALUES (:id, :m_tstz, :m_ts, :m_date, :m_int4, :m_int8, :m_num, :l_tstz, :l_ts, :l_date, :l_int4, :l_int8, :l_num, :other_multi, :other_list)
RETURNING *;

-- name: FindRangeList :one
SELECT * FROM range_lists
WHERE id = :id
  AND m_tstz = :m_tstz AND m_ts = :m_ts AND m_date = :m_date AND m_int4 = :m_int4 AND m_int8 = :m_int8 AND m_num = :m_num
  AND l_tstz = :l_tstz AND l_ts = :l_ts AND l_date = :l_date::daterange[]::stay[] AND l_int4 = :l_int4 AND l_int8 = :l_int8 AND l_num = :l_num;

-- name: UnnestRangeList :many
-- PostgreSQL's own list of the ranges in a multirange.
SELECT unnest(m_tstz) AS one FROM range_lists WHERE id = :id;

-- name: RangeListContains :one
SELECT count(*) FILTER (WHERE m_int4 @> :point::int4) AS point, count(*) FILTER (WHERE m_int4 @> :range::int4range) AS range,
  count(*) FILTER (WHERE m_int4 && :multi) AS multi, count(*) FILTER (WHERE :one::int4range = ANY (l_int4)) AS one,
  count(*) FILTER (WHERE m_int4 @> :part) AS part
FROM range_lists WHERE id = :id;

-- name: FreeTime :one
SELECT coalesce(range_agg(a_tstzrange), '{}') AS all_ranges, range_agg(a_tstzrange) FILTER (WHERE FALSE) AS none FROM ranges;

-- name: Received :many
-- The text of this query, as PostgreSQL has received it, and some of the values.
SELECT current_query() AS sql, :text::text AS text, :list::text[] AS list
FROM required r
WHERE r.a_text <> :other
  -- @opt Like
  AND r.a_text NOT LIKE :like
  AND (
    -- @opt Mood
    r.a_mood <> :mood
    -- @opt Always
    OR r.a_text <> :always
  )
ORDER BY
  -- @sort Text
  coalesce(r.a_text, :sorted),
  -- @sort ID
  r.id
LIMIT :limit;

-- name: AddPaper :one
INSERT INTO papers (id, org_id, up_id, batch) VALUES (:id, :org_id, :up_id, :batch) RETURNING *;

-- name: FindPapers :many
SELECT * FROM papers
WHERE org_id = :org_id
  -- @opt In
  AND id = ANY(:ids)
  -- @opt Below
  AND up_id = :up_id
  -- @opt InBatches
  AND batch = ANY(:batches)
ORDER BY id;

-- name: PaperIDs :one
SELECT array_agg(id ORDER BY id) AS ids, count(*) AS n FROM papers WHERE org_id = :org_id;

-- name: PaperByText :one
SELECT id, id::text AS shown FROM papers WHERE org_id = :org_id AND id::text = :shown;
