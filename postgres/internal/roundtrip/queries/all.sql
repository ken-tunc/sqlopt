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
