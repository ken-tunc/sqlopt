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
