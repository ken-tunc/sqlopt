-- STRICT makes SQLite refuse values of another type. Times are milliseconds
-- since 1970, because SQLite has no type for them.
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
  due_at     INTEGER,
  updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE shares (
  document_id INTEGER NOT NULL REFERENCES documents,
  user_id     INTEGER NOT NULL REFERENCES users,
  PRIMARY KEY (document_id, user_id)
) STRICT;

CREATE TABLE favorites (
  folder_id   INTEGER NOT NULL,
  document_id INTEGER NOT NULL REFERENCES documents,
  added_at    INTEGER NOT NULL,
  PRIMARY KEY (folder_id, document_id)
) STRICT;
