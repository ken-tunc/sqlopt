-- Every supported type, as a value that is always there and as one that may be
-- NULL.
CREATE TABLE required (
  id INTEGER PRIMARY KEY,
  a_integer INTEGER NOT NULL,
  a_int INT NOT NULL,
  a_bigint BIGINT NOT NULL,
  a_smallint SMALLINT NOT NULL,
  a_tinyint TINYINT NOT NULL,
  a_text TEXT NOT NULL,
  a_varchar VARCHAR(20) NOT NULL,
  a_char CHAR(3) NOT NULL,
  a_real REAL NOT NULL,
  a_double DOUBLE NOT NULL,
  a_precision DOUBLE PRECISION NOT NULL,
  a_float FLOAT NOT NULL,
  a_blob BLOB NOT NULL,
  a_boolean BOOLEAN NOT NULL,
  a_bool BOOL NOT NULL
);

CREATE TABLE optional (
  id INTEGER PRIMARY KEY,
  a_integer INTEGER,
  a_int INT,
  a_bigint BIGINT,
  a_smallint SMALLINT,
  a_tinyint TINYINT,
  a_text TEXT,
  a_varchar VARCHAR(20),
  a_char CHAR(3),
  a_real REAL,
  a_double DOUBLE,
  a_precision DOUBLE PRECISION,
  a_float FLOAT,
  a_blob BLOB,
  a_boolean BOOLEAN,
  a_bool BOOL
);

-- JSON with a Go type, see "json" in sqlopt.json.
CREATE TABLE documents (
  id INTEGER PRIMARY KEY,
  a_json TEXT NOT NULL,
  a_jsonb TEXT NOT NULL,
  other_json TEXT,
  other_jsonb TEXT,
  plain TEXT
);
