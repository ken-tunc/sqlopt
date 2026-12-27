-- name: SetOrg :one
SELECT set_config('app.org_id', CAST(CAST(:org_id AS bigint) AS text), true) AS org_id;

-- name: Documents :many
SELECT d.* FROM documents d ORDER BY d.id;

-- name: AddDocument :one
INSERT INTO documents (org_id, title) VALUES (:org_id, :title) RETURNING *;

-- name: Attachments :many
SELECT a.* FROM attachments a JOIN documents d ON d.id = a.document_id ORDER BY a.id;

-- name: AddAttachment :one
INSERT INTO attachments (document_id, name)
VALUES ((SELECT d.id FROM documents d WHERE d.id = :document_id), :name)
RETURNING *;
