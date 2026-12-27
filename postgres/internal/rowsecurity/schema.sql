-- PostgreSQL keeps the documents of tenants apart. The setting app.org_id has
-- the tenant of a transaction.
CREATE TABLE users (
  id   bigint PRIMARY KEY,
  name text NOT NULL
);

CREATE TABLE documents (
  id     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  org_id bigint NOT NULL,
  title  text NOT NULL
);
ALTER TABLE documents ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant ON documents USING (org_id = current_setting('app.org_id')::bigint);

-- Attachments have no policy of their own.
CREATE TABLE attachments (
  id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  document_id bigint NOT NULL REFERENCES documents,
  name        text NOT NULL
);
