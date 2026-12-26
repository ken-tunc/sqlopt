-- name: SearchDocs :many
SELECT d.*
FROM documents d
-- @opt InFolder
JOIN favorites f ON f.document_id = d.id AND f.folder_id = :folder_id
WHERE d.org_id = :org_id
  -- @opt TitleLike
  AND d.title LIKE :title
  -- @opt Statuses
  AND d.status IN (SELECT value FROM json_each(CAST(:statuses AS TEXT)))
  -- @opt UpdatedBetween
  AND d.updated_at BETWEEN :updated_from AND :updated_to
  -- @opt AddedSince
  AND f.added_at >= :since
  AND (
    -- @opt Own
    d.owner_id = :viewer_id
    -- @opt OrgWide
    OR d.visibility = 'org'
    -- @opt Shared
    OR EXISTS (SELECT 1 FROM shares s WHERE s.document_id = d.id AND s.user_id = :viewer_id)
    -- @opt Everyone
    OR TRUE
  )
ORDER BY
  -- @sort Title
  d.title,
  -- @sort UpdatedAt
  d.updated_at,
  -- @sort DueAt
  d.due_at ASC NULLS LAST,
  -- @sort AddedAt
  f.added_at,
  d.id
LIMIT :limit;

-- name: GetDoc :one
SELECT d.* FROM documents d WHERE d.org_id = :org_id AND d.id = :id;

-- name: CreateDoc :one
INSERT INTO documents (org_id, owner_id, title, visibility, due_at, updated_at)
VALUES (:org_id, :owner_id, :title, :visibility, :due_at, :now)
RETURNING *;

-- name: UpdateDoc :exec
UPDATE documents SET
  -- @opt Title
  title = :title,
  -- @opt DueAt
  due_at = :due_at,
  updated_at = :now
WHERE org_id = :org_id AND id = :id;

-- name: ArchiveDocs :exec
UPDATE documents SET status = 'archived', updated_at = :now
WHERE org_id = :org_id
  -- @opt OwnedBy
  AND owner_id = :owner_id
  -- @opt NotTouchedSince
  AND updated_at < :before;

-- name: CountByStatus :many
SELECT d.status, count(*) AS total, CAST(max(s.user_id) AS INTEGER) AS last_user
FROM documents d
LEFT JOIN shares s ON s.document_id = d.id
WHERE d.org_id = :org_id
GROUP BY d.status
ORDER BY d.status;
