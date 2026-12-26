# sqlopt

Plain SQL files, optional parts, typed Go code.

> **Status: early development.** This repository currently holds the
> specification, its proofs, the SQL reader with its safety checks, and the query
> renderer. Database support and code generation come next.

You write SQL that runs as it is. A comment marks what is optional:

```sql
-- name: SearchDocs :many
SELECT d.id, d.title FROM documents d
-- @opt InFolder
JOIN favorites f ON f.document_id = d.id AND f.folder_id = :folder_id
WHERE d.org_id = :org_id
  -- @opt AddedSince
  AND f.added_at >= :since
ORDER BY
  -- @sort Title
  d.title,
  -- @sort AddedAt
  f.added_at,
  d.id;
```

The branches are ordinary Go:

```go
q := db.SearchDocs(orgID)
q.OrderBy(q.Sort.Title.Asc())
if folderID != nil {
	in := q.InFolder(*folderID)
	in.AddedSince(since) // exists only after InFolder
	q.OrderBy(in.Sort.AddedAt.Desc())
}
docs, err := q.All(ctx)
```

## Goals

- **Safe by default, whoever writes the code.** Go code can select fragments and
  pass values. It cannot pass SQL. Forgetting a permission shows fewer rows, not
  more.
- **Checked against the real database.** Types come from the database, and it
  confirms how every fragment was cut.
- **Few dependencies.** The core and the generated code use the standard library;
  each database adds its driver and nothing else.

PostgreSQL is the first target, SQLite the second.

## How correctness is kept

[SPEC.md](SPEC.md) lists the rules and the properties they give. The selection
rules are modelled and proved in Lean ([proofs/](proofs)), and the Go renderer is
compared with that model on random queries. Mutation tests check the tests.

```sh
make test    # Go tests
make prove   # check the proofs (needs Lean, see proofs/lean-toolchain)
make model   # compare reading and rendering with the model
make mutate  # break the code everywhere; the tests must notice (1 to 2 minutes)
make fuzz    # feed the reader arbitrary text
```

Lean is a development tool only. Users of sqlopt never need it.
