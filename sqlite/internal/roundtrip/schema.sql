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

-- Times as text.
CREATE TABLE times (
  id INTEGER PRIMARY KEY,
  a_time TEXT NOT NULL CHECK (a_time IS strftime('%Y-%m-%d %H:%M:%f', a_time)),
  a_day TEXT NOT NULL CHECK (a_day IS strftime('%Y-%m-%d', a_day)),
  other_time TEXT DEFAULT (strftime('%Y-%m-%d %H:%M:%f', 'now')) CHECK (other_time IS strftime('%Y-%m-%d %H:%M:%f', other_time)),
  other_day TEXT CHECK (other_day IS strftime('%Y-%m-%d', other_day))
) STRICT;

CREATE VIEW recent AS SELECT id, a_time AS at, other_day FROM times;


-- Full-text search. The triggers keep the index up to date.
CREATE TABLE entries (
  id INTEGER PRIMARY KEY,
  body TEXT NOT NULL,
  size INTEGER NOT NULL,
  day TEXT CHECK (day IS strftime('%Y-%m-%d', day)),
  done BOOLEAN NOT NULL DEFAULT FALSE
);

CREATE VIRTUAL TABLE entries_fts USING fts5(
  body, size UNINDEXED, day UNINDEXED, done UNINDEXED,
  content='entries', content_rowid='id', tokenize='trigram'
);

CREATE TRIGGER entries_insert AFTER INSERT ON entries BEGIN
  INSERT INTO entries_fts (rowid, body) VALUES (new.id, new.body);
END;

CREATE TRIGGER entries_delete AFTER DELETE ON entries BEGIN
  INSERT INTO entries_fts (entries_fts, rowid, body) VALUES ('delete', old.id, old.body);
END;

CREATE TRIGGER entries_update AFTER UPDATE ON entries BEGIN
  INSERT INTO entries_fts (entries_fts, rowid, body) VALUES ('delete', old.id, old.body);
  INSERT INTO entries_fts (rowid, body) VALUES (new.id, new.body);
END;

CREATE VIRTUAL TABLE notes USING fts5(title, body);
