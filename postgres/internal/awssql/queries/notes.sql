-- name: AddNote :exec
INSERT INTO notes (body) VALUES (:body);

-- name: AllNotes :many
SELECT n.body FROM notes n ORDER BY n.id;
