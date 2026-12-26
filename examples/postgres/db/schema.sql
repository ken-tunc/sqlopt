CREATE TYPE doc_status AS ENUM ('draft', 'published', 'archived');

CREATE TABLE users (
  id   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  name text NOT NULL
);

CREATE TABLE documents (
  id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  org_id     bigint NOT NULL,
  owner_id   bigint NOT NULL REFERENCES users,
  title      text NOT NULL,
  status     doc_status NOT NULL DEFAULT 'draft',
  visibility text NOT NULL DEFAULT 'private',
  tags       text[] NOT NULL DEFAULT '{}',
  due_at     timestamptz,
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE shares (
  document_id bigint NOT NULL REFERENCES documents,
  user_id     bigint NOT NULL REFERENCES users,
  PRIMARY KEY (document_id, user_id)
);

CREATE TABLE favorites (
  folder_id   bigint NOT NULL,
  document_id bigint NOT NULL REFERENCES documents,
  added_at    timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (folder_id, document_id)
);
