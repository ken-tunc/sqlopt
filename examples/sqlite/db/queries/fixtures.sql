-- name: AddUser :one
INSERT INTO users (name) VALUES (:name) RETURNING *;

-- name: AddDoc :one
INSERT INTO documents (org_id, owner_id, title, status, visibility, due_at, updated_at)
VALUES (:org_id, :owner_id, :title, :status, :visibility, :due_at, :updated_at)
RETURNING *;

-- name: AddShare :exec
INSERT INTO shares (document_id, user_id) VALUES ((SELECT d.id FROM documents d WHERE d.org_id = :org_id AND d.id = :document_id), :user_id);

-- name: AddFavorite :exec
INSERT INTO favorites (folder_id, document_id, added_at) VALUES (:folder_id, (SELECT d.id FROM documents d WHERE d.org_id = :org_id AND d.id = :document_id), :added_at);

-- name: AllDocs :many
SELECT * FROM documents d WHERE d.org_id = :org_id ORDER BY d.id;
