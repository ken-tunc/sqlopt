# sqlopt

Plain SQL files, optional parts, typed Go code.

> **Status: beta.** PostgreSQL and SQLite work. The notation, `sqlopt.json` and the
> generated code may still change; see [Versions](#versions).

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
org := db.ForTenant(claims.OrgID) // once, where the user is verified

q := org.SearchDocs()
q.OrderBy(q.Sort.Title.Asc())
if folderID != nil {
	in := q.InFolder(*folderID)
	in.AddedSince(since) // exists only after InFolder
	q.OrderBy(in.Sort.AddedAt.Desc())
} else {
	q.Everything() // without it, a query without a filter is an error
}
docs, err := q.All(ctx)
```

`folderID` is a `FolderID`, a type that sqlopt generates, so that swapped arguments do not
compile.

`:org_id` is the tenant, because `sqlopt.json` says so. It is no argument of `SearchDocs`: a query
about a tenant exists only after `ForTenant`, and only the packages that you list may call that.
All other code gets `org`, a `*gen.TenantDB`, and cannot reach another tenant with it.
[SPEC.md](SPEC.md#where-the-tenant-comes-from) has the details.

If all filters of a query are optional and none is chosen, the query is an error, because
a forgotten filter would show every row. `Everything` says that every row is meant.
[SPEC.md](SPEC.md#forgotten-filters) says what counts as a filter.

A table that no condition connects with the others is an error too. SQL accepts
`EXISTS (SELECT 1 FROM shares s WHERE s.user_id = :viewer_id)` without
`s.document_id = d.id`, and then everyone with one share sees every document.
[SPEC.md](SPEC.md#tables-that-nothing-connects) says how to ask for every pair of rows.

A transaction takes options, such as the isolation level:

```go
err := db.Tx(ctx, func(tx *gen.Tx) error {
	// tx has the same queries as db
}, gen.Serializable, gen.ReadOnly)
```

Each database has [its own](SPEC.md#transactions). `db.Tx` never commits after a query has
failed, even if the function returns nil.

[examples/postgres](examples/postgres) and [examples/sqlite](examples/sqlite) are
complete projects.

## Usage

Add the command to your project. Its version is then in your `go.mod`, so that every
developer and CI generate the same code:

```sh
go get -tool github.com/ken-tunc/sqlopt/postgres/cmd/sqlopt-postgres@latest
```

`sqlopt.json` says where things are:

```json
{
  "schema": "db/schema.sql",
  "queries": "db/queries",
  "out": "db/gen",
  "package": "gen",
  "import": "example.com/app/db/gen",
  "require": {"documents": "org_id"},
  "through": {"attachments": "document_id"},
  "shared": ["users"],
  "tenant_from": ["auth"],
  "types": {"documents.org_id": "OrgID"}
}
```

| Setting | Meaning |
|---|---|
| `require` | table and its tenant column: every query that uses the table must compare the column with the tenant, and can write nothing else into it |
| `through` | table without a tenant column, and its foreign key: every use must be joined with the parent |
| `shared` | tables that belong to no tenant; `["*"]` if the application has no tenants |
| `tenant_from` | directories whose code may call `ForTenant`; tests always may |
| `types` | Go types for keys that have no foreign key |
| `json` | Go types for JSON columns, such as `"documents.meta": "example.com/app/docmeta.Meta"` |
| `driver` | PostgreSQL: another `database/sql` driver around pgx, see below |
| `sampled` | queries with too many combinations to check them all |
| `allow_dirs`, `allow_imports` | exceptions from `lint`, which looks for code that bypasses sqlopt or its own transaction, or chooses a tenant where it may not, queries that never run and ignored errors |

```sh
export SQLOPT_DSN=postgres://user:password@localhost/postgres
go tool sqlopt-postgres gen    # check the queries and write the Go code
go mod tidy                    # after the first gen: adds what the generated code imports
go tool sqlopt-postgres check  # for CI: is the code up to date, does Go code bypass it?
```

`SQLOPT_DSN` names a server where sqlopt may create a scratch database, which it
removes afterwards. sqlopt and the code it writes need Go 1.27 or later.

For SQLite, use `github.com/ken-tunc/sqlopt/sqlite/cmd/sqlopt-sqlite`. It needs no server and
no `SQLOPT_DSN`. SQLite does not tell the types of expressions, so some need a CAST;
[SPEC.md](SPEC.md#sqlite) has the details. [Full-text search](SPEC.md#full-text-search) with
FTS5 works without further settings.

The generated code opens PostgreSQL with pgx. `driver` replaces it with a driver that wraps
pgx, such as the [AWS Advanced Go Wrapper](https://github.com/aws/aws-advanced-go-wrapper)
for failover in Aurora:

```json
"driver": {"name": "awssql-pgx", "import": "github.com/aws/aws-advanced-go-wrapper/pgx-driver"}
```

`name` is the name for `sql.Open`, and `import` the package that registers it. Add that
module to yours with `go get`. [SPEC.md](SPEC.md#other-drivers) says what to know about it.

Every table must be under `require`, `through` or `shared`, so that a new one cannot be
forgotten. Tables that PostgreSQL protects with row-level security need no entry and no
conditions; call `db.Check` at startup then, which fails if the role of the application is
not subject to the policies. [SPEC.md](SPEC.md#whose-rows-a-table-has) has the rules.

A column listed under `json` is read and stored as your own struct. A document with a
field that the struct does not have is an error, so nothing is lost when you write it
back. [SPEC.md](SPEC.md#json) says how to add a field safely.

Ranges of PostgreSQL have their own Go type, in the package `pgrange` below the generated
one: `pgrange.Of(from, to)` is `[from,to)`. A range that was never set is an error, not
"everything". [SPEC.md](SPEC.md#ranges) has the rules.

Protect `sqlopt.json` and the CI configuration with a required review. They are
what an author, human or AI, would have to change to get around the checks.

### SQL injection

Values never get into the SQL text, which is [proved](SPEC.md#properties). Two things are
outside of that proof, and sqlopt does **not** notice them:

- **Do not use `default_query_exec_mode=simple_protocol` in the DSN.** pgx then writes the
  values into the text itself, and safety depends on its quoting.
- **Do not pass a value to a database function that runs it as SQL**, such as
  `query_to_xml(:sql, ...)`, `ts_stat(:sql)`, or a function of your own that puts it
  together with `EXECUTE`. Look for this when you review query files.

A strict mode that rejects them is an idea for later:
[#43](https://github.com/ken-tunc/sqlopt/issues/43).

## Versions

While the version starts with `v0`, a new minor version (`v0.1.0` to `v0.2.0`) may need
changes in your project, and the
[release notes](https://github.com/ken-tunc/sqlopt/releases) say which. A patch version
(`v0.1.0` to `v0.1.1`) does not.

Run `gen` again after every update. The generated code contains everything it needs at
run time, so a fix reaches your application only then.

The commands are the interface. Do not import the Go packages of the modules
`sqlopt/postgres` and `sqlopt/sqlite`; they change without notice.

When you report a bug, add the output of `go tool sqlopt-postgres version`.

## Goals

- **Safe by default, whoever writes the code.** Go code can select fragments and
  pass values. It cannot pass SQL. Forgetting a permission shows fewer rows, not
  more. Forgetting all filters is an error.
- **Checked against the real database.** Types come from the database, and it
  confirms how every fragment was cut.
- **Few dependencies.** The core and the generated code use the standard library;
  each database adds its driver and nothing else.

## How correctness is kept

[SPEC.md](SPEC.md) lists the rules and the properties they give. The selection
rules are modelled and proved in Lean ([proofs/](proofs)): for whole queries with joins and
subqueries, rows of other tenants have no influence on the result, and forgetting a
permission adds no row. An outer join never makes a result column NULL that is not a
pointer in Go. No value has influence on the SQL text, apart from what is said
[above](#sql-injection). The Go code is compared with that model on random queries.
Random queries also run on real databases, and mutation tests check the tests.

```sh
make test    # Go tests
make prove   # check the proofs (needs Lean, see proofs/lean-toolchain)
make model   # compare the Go code with the model
make mutate  # break the code everywhere; the tests must notice (1 to 2 minutes)
make fuzz    # feed the reader arbitrary text

make sqlite  # everything for SQLite, and the example
make mutate-sqlite

# With SQLOPT_DSN set:
make postgres         # everything that needs a database, and the example
make mutate-postgres
make awssql           # the generated code on the AWS wrapper
make -j3 cover        # coverage of all modules together, as in the comment on a PR
make generate         # after changing the generator
```

Lean is a development tool only. Users of sqlopt never need it.
