-- STRICT makes SQLite refuse values of another type. SQLite has no type for
-- times: the CHECKs make sure that all of them are text in one format, in UTC.
-- sqlopt recognises these CHECKs, and the columns are a time.Time in Go.
CREATE TABLE users (
  id   INTEGER PRIMARY KEY,
  name TEXT NOT NULL
) STRICT;

CREATE TABLE documents (
  id         INTEGER PRIMARY KEY,
  org_id     INTEGER NOT NULL,
  owner_id   INTEGER NOT NULL REFERENCES users,
  title      TEXT NOT NULL,
  status     TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published', 'archived')),
  visibility TEXT NOT NULL DEFAULT 'private',
  due_at     TEXT CHECK (due_at IS strftime('%Y-%m-%d %H:%M:%f', due_at)),
  updated_at TEXT NOT NULL CHECK (updated_at IS strftime('%Y-%m-%d %H:%M:%f', updated_at))
) STRICT;

CREATE TABLE shares (
  document_id INTEGER NOT NULL REFERENCES documents,
  user_id     INTEGER NOT NULL REFERENCES users,
  PRIMARY KEY (document_id, user_id)
) STRICT;

CREATE TABLE favorites (
  folder_id   INTEGER NOT NULL,
  document_id INTEGER NOT NULL REFERENCES documents,
  added_at    TEXT NOT NULL CHECK (added_at IS strftime('%Y-%m-%d %H:%M:%f', added_at)),
  PRIMARY KEY (folder_id, document_id)
) STRICT;
