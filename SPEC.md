# sqlopt specification

This document defines the notation and what sqlopt guarantees. PostgreSQL and
SQLite are supported. The tests run on PostgreSQL 15 to 19 and on the SQLite that
comes with the driver.

## Notation

A query starts with `-- name: QueryName :many`, `:one` or `:exec`. Values are
written `:name`. Two markers exist. A marker is a line comment on its own line,
directly before the thing it marks.

| Marker | Marks | Choice made in Go |
|---|---|---|
| `-- @opt Name` | one condition, JOIN, ORDER BY item or SET item | in or out |
| `-- @sort Name` | one ORDER BY key | in or out, position, direction |

The file is valid SQL with every fragment present.

### `@opt`

- An unselected fragment is left out together with its `AND`, `OR` or comma.
- If nothing is left, an AND list becomes `TRUE`, an OR list becomes `FALSE`, and
  ORDER BY disappears. A SET list without items is an error before the query runs.
- A fragment that uses an alias defined by an optional JOIN depends on that JOIN.
  It becomes a method of the value that selecting the JOIN returns.
- A name may appear on several fragments. Selecting it selects all of them.

### `@sort`

- Chosen keys are placed where the `@sort` keys are written, in the order Go
  gives them. Keys without a marker always stay.
- `ASC` or `DESC` written in the SQL fixes the direction. `NULLS FIRST` and
  `NULLS LAST` are kept.

### Forgotten filters

If a query has optional filters and no other, Go code must choose one. Otherwise `All`,
`One` and `Exec` return an error that names them, and nothing is sent to the database:

```go
q := db.SearchDocs() // db is a *gen.TenantDB
if title != "" {
	q.TitleLike(title)
} else {
	q.Everything() // every document of the tenant is meant
}
```

`Everything` exists only for these queries. It takes nothing away: chosen filters,
permissions and conditions without a marker still apply. So better call it only where no
filter is chosen, as above. Called every time, it hides a filter that is forgotten.

| Part of the query | Counts as |
|---|---|
| condition without a marker that uses a value, in WHERE, HAVING or the ON of an inner JOIN | a filter that is always there: nothing has to be chosen |
| the same, comparing a table listed under `require` with its tenant | nothing |
| condition without a marker and without a value, such as `d.deleted_at IS NULL` or `TRUE` | nothing |
| `@opt` on a condition of an AND, with or without a value | optional filter |
| `@opt` on an inner JOIN that uses a value | optional filter |
| `@opt` on an inner JOIN without a value | nothing: often it is there to sort by |
| permissions: an OR with at least one marker | nothing: they say who may see a row, not which rows are wanted |
| function in FROM that uses a value, such as `unnest(:ids)` | like a condition |
| subquery in FROM, after EXISTS or after IN, and common table expression | what is inside counts |
| value that a subquery after IN returns, such as `IN (SELECT unnest(:ids))` or `IN (VALUES (:a))` | like a condition |
| ON of a LEFT JOIN, and the side of an outer join that can be NULL | nothing: the rows of the other side stay |
| ORDER BY, `@sort`, LIMIT, SET, any other select list | nothing |

- Each side of a UNION or INTERSECT needs a filter of its own. A side without any optional
  filter needs none: there is nothing to forget.
- This also goes for UPDATE, DELETE and INSERT ... SELECT, below WITH too. G8 asks for a value there,
  but the tenant is enough for it.
- A value that is compared with the tenant column of a listed table is that of the tenant
  wherever it is used.
- A FULL JOIN needs a filter in WHERE, even if both sides have one.

## Rejected before any code is generated

`internal/query` enforces G1 to G8 from the text, and G10 and G11 with the columns of the
schema. `internal/check` enforces G9 and asks the database, as described under "What the
database confirms".

| Rule | Without it |
|---|---|
| G1. A comment starting with `@` that is not a valid marker | a typo makes an optional condition permanent |
| G2. AND and OR mixed at the level of a marker | the cut would not follow SQL precedence |
| G3. `@opt` inside `NOT`, `NOT IN`, `NOT EXISTS`, `EXCEPT` or an expression, in a CTE used in one of these, or on an OR condition that decides which rows an outer join finds or what a subquery counts | leaving a condition out can widen the result |
| G4. `@opt` inside an OR, on a condition of an AND or on a JOIN of a subquery | forgetting it widens a permission |
| G5. One name on both an OR condition and anything else | forgetting it can widen the result |
| G6. A part that is always present uses an optional alias | the query breaks when the JOIN is left out |
| G7. A table listed under `require` without its condition, or with an optional one; one listed under `through` that is not tied to its parent; a query about two tenants, or one that writes another tenant into a row | rows of other tenants become visible, or a row goes to another tenant |
| G8. UPDATE or DELETE without a required condition that uses a value | every row can change |
| G9. More fragment combinations than can be checked | an unchecked combination fails in production |
| G10. A name in a subquery that is a column of a table outside, without that table before it | `d.id IN (SELECT id FROM shares ...)` compares `d.id` with itself |
| G11. A table that no condition connects with the others | every row of one goes with every row of the other |

G4, as SQL that is rejected:

```sql
AND (
  d.owner_id = :viewer_id
  OR (s.user_id = :viewer_id
      -- @opt NotExpired
      AND s.expires_at > now())
)
```

Write the condition without a marker, or mark the whole group.

G3 includes outer joins because `LEFT JOIN blocks b ON ... WHERE b.id IS NULL`
looks for what is missing, like `NOT EXISTS`. An OR group in that ON without any
selected condition finds no block, and every blocked row appears.

Details that are easy to miss:

- G3 also covers a common table expression that contains markers, directly or
  through another one. It may be joined, but not used inside a condition or
  after `EXCEPT`.
- G3 looks at the ON of every outer join and at what stands on its side that can
  be NULL, subqueries and common table expressions included.
- G3 also covers `JOIN (SELECT count(*) AS n FROM docs d WHERE (...)) x ON x.n = 0`.
  Without a selected condition in the group, `n` is 0 and rows appear. So a marker on an
  OR condition must not be below an aggregate or window function, or in a select list,
  unless that belongs to the query itself, where it cannot decide which rows appear. The
  database names its aggregate and window functions, your own included.
  `internal/check` runs this part.
  - `count(*)`, `row_number()` and the like are fine in the select list of the query itself
    and of a subquery in that select list, but not together with a HAVING that uses one.
  - No other part of the query may read such a value again: not the WHERE of a DO UPDATE
    through `excluded`, and in SQLite, where these know the names of the select list, not
    WHERE, ON, HAVING or the arguments of a function in FROM.
  - Such a value cannot decide which row a write conflicts with: not in a column of
    `ON CONFLICT (...)`, and not with `ON CONFLICT` without columns, `OR IGNORE` or
    `OR REPLACE`, where any key can be the one.
  - A SELECT with such a subquery in its select list cannot have a GROUP BY, which could
    refer to the value by its name or position. Group in a derived table instead.
  - For "the latest visible document of each folder", use `DISTINCT ON` or a subquery
    with `LIMIT 1` instead of `row_number()` in a derived table.
- G3 rejects markers in a subquery that is an argument of a function in FROM, in the ON
  of a join in parentheses, and in LIMIT, where NULL means no limit. A common table
  expression with markers cannot be used there either.
- G4 covers JOINs too, and subqueries anywhere below the OR.
- G5 counts every place where the name is used.
- G7 accepts `column = :param`, or `column = column` of another listed table that
  is filtered itself. It must be a condition of the SELECT that reads the table:
  one inside `NOT EXISTS (...)` says nothing about the outer row. A condition in
  the ON of an outer join filters only the side that can be NULL.
- G7 on `INSERT ... ON CONFLICT DO UPDATE` needs a WHERE that compares the
  existing row with a `:param` or with `excluded`. The conflicting row may belong
  to another tenant.
- G7 also rejects a view that reads a listed table, and a partition or an
  inheriting table that shares rows with one, unless it is listed itself. It
  rejects a listed column without a Go type of its own.
- G9 allows 4,096 combinations. A query named under `sampled` may have more.
  Then only pairs are checked: nothing, everything, every two fragments, and
  everything but one. The command says so each time.
- G7 rejects `INSERT OR REPLACE` and `UPDATE OR REPLACE` on a listed table for the
  same reason, a listed table with `ON CONFLICT REPLACE` in the schema, and one
  whose columns are renamed, as in `docs AS d(a, b)`.
- As a second line of defense, the name of a listed table, or of a CTE with markers,
  after FROM, JOIN, UPDATE or INTO is an error if it was not read as a table there.
- When sqlopt cannot tell, it rejects.

### Tables that nothing connects

SQL accepts all of these, and each shows every document to everyone who has any share:

```sql
-- G10: shares has no column id, so SQL reads the id of the documents outside
WHERE d.org_id = :org_id AND d.id IN (SELECT id FROM shares WHERE user_id = :viewer_id)

-- G11: s.document_id = d.id is missing
WHERE d.org_id = :org_id AND EXISTS (SELECT 1 FROM shares s WHERE s.user_id = :viewer_id)
FROM documents d JOIN shares s ON s.user_id = :viewer_id WHERE d.org_id = :org_id
FROM documents d, shares s WHERE d.org_id = :org_id AND (d.owner_id = :viewer_id OR s.user_id = :viewer_id)
```

G10: write `d.id` if you mean the table outside. If sqlopt does not know all columns of the
tables inside, because one is a function for example, it asks for the table too.

G11: all relations in the FROM of a SELECT, UPDATE or DELETE must hang together, directly or
through others. That includes subqueries, common table expressions and functions.

- A condition in WHERE, ON or HAVING connects the relations whose columns it uses. Conditions
  between ANDs and ORs are looked at one by one: `d.owner_id = :v OR s.user_id = :v` connects
  nothing.
- `USING` and `NATURAL JOIN` connect by the columns that both sides have.
- A subquery in a condition connects what its own conditions connect, and what is compared
  with its result.
- A function, or a subquery after LATERAL, is connected with the tables that it uses:
  `unnest(d.tags)`.
- What is in a subquery after `EXISTS` must also be connected with the row outside, if there is one. After
  `IN` the comparison does that. This goes for each side of a UNION or INTERSECT: write a condition, because
  `EXISTS (SELECT ... INTERSECT SELECT d.id)` is not recognised.
- With markers, this must hold for every selection. A condition with `@opt` cannot be the only connection,
  unless it has the name of the optional JOIN that it connects. In an OR where every condition has a marker,
  each one has to connect.

If you want an unconnected table, say so:

| Meant | Write |
|---|---|
| every pair of rows, or a value for all rows | `CROSS JOIN` |
| a condition that is the same for every row, such as "the viewer is an admin" | `:viewer_id IN (SELECT a.user_id FROM admins a)` instead of `EXISTS` |

The same value on both sides is no connection: instead of
`JOIN users u ON u.id = :v WHERE d.owner_id = :v`, write `u.id = d.owner_id`.

What G10 and G11 do not notice:

- a wrong connection: `s.user_id = d.owner_id` instead of `s.document_id = d.id`;
- `d.id IN (SELECT d.id FROM shares s ...)`, with the table outside written out;
- a condition that connects only some rows: `s.document_id = d.id OR s.public`;
- one side of a UNION in FROM or after IN that is not connected while the other one is.

### Whose rows a table has

Every table must be listed in `sqlopt.json` under one of these settings. `gen` and
`check` fail with the names of the others, so a new table cannot be forgotten.

```json
"require": {"documents": "org_id"},
"through": {"attachments": "document_id"},
"shared":  ["users"]
```

| Setting | The rows | Rule for queries (G7) |
|---|---|---|
| `require` | have the tenant in this column | every use compares the column with the tenant |
| `through` | belong to the tenant of the row that this foreign key refers to | every use is tied to one of the parent, which has a rule of its own |
| `shared` | belong to no tenant | none |

`"shared": ["*"]`, and nothing else, says that there are no tenants at all.

A use of a child is tied to its parent by one of these, without a marker and not below OR
or NOT:

```sql
FROM attachments a JOIN documents d ON d.id = a.document_id   -- also in WHERE
a.document_id IN (SELECT d.id FROM documents d WHERE ...)     -- a single SELECT
```

- Another child with the same key will do, if that is tied: `s.document_id = a.document_id`.
- The ON of an inner join without a marker counts for all relations before it, the ON of a
  LEFT JOIN only for the relation that it joins.
- An EXISTS in the WHERE of the child does not count. Write IN.
- The link of a new row must be read from the parent. A value could name the parent of
  another tenant, and the row would appear there:

  ```sql
  INSERT INTO attachments (document_id, name)
  VALUES ((SELECT d.id FROM documents d WHERE d.org_id = :org_id AND d.id = :document_id), :name)
  ```

  NOT NULL makes this an error if the document is not there. If the column accepts NULL,
  or is an INTEGER PRIMARY KEY of SQLite, which gets a new number instead, only
  `INSERT ... SELECT d.id, ... FROM documents d WHERE ...` is accepted. It adds no row then,
  and `Exec` returns 0. The parent must not come from an outer join, and there can be no
  aggregate function without GROUP BY, and no ROLLUP: these give NULL after all.
- UPDATE cannot change the link, also not as `rowid` in SQLite. `ON CONFLICT DO UPDATE` needs
  `WHERE attachments.document_id = excluded.document_id`. `ON CONFLICT DO SELECT` of
  PostgreSQL 19 is rejected for tables under `require` and `through`.

The tenant is one `:param` in the whole query, and the only thing that goes into a column
under `require`:

- A query in which such columns must equal two different values, `:org` and `:other`, is
  rejected. Write two queries, and run them in one transaction if they belong together.
  Further comparisons that only take rows away, such as `d.org_id <> :other`, are accepted.
- INSERT writes the `:param` itself, or the column under `require` of a table that the SELECT
  reads: `VALUES (:org_id, ...)`, `SELECT d.org_id, ... FROM documents d WHERE d.org_id = :org_id`.
  A cast to the type of the column is accepted, as in `CAST(:org_id AS bigint)`. A constant, an
  expression such as `:org_id + 1`, and a column of another table are not.
- INSERT must name its columns. If it leaves out the column under `require`, the row gets the
  default of the schema. That is how a new tenant gets its number, when `orgs.id` is listed.
- UPDATE and `ON CONFLICT DO UPDATE` cannot change the column, also not as `rowid` in SQLite.

What the settings themselves must satisfy:

- All columns under `require` have the same Go type, because there is one kind of tenant.

- The column under `through` has a foreign key of its own to a table that is not shared.
- The column under `require` has no foreign key to such a table, unless that is the tenant
  column there, as in `documents.org_id` and `orgs.id`. `document_id = :document_id` says
  nothing about the tenant.
- A shared table has no foreign key to a table that is not shared. If every tenant may see
  the rows, list the column too: `"shared": ["users", "users.last_document_id"]`.
- Views need no entry: one that shows rows of a table under `require` or `through` is
  rejected where it is used, until it is listed under `require` with its own column.
  The same goes for partitions; list the partitioned table. A table that inherits from a
  shared one needs an entry of its own.

#### Where the tenant comes from

A condition on the tenant is worth as much as the value it gets. An ID that the user has sent
is a value like any other. So the generated methods do not take the tenant. It is chosen in one
place, next to the code that verifies who is asking:

```go
org := db.ForTenant(claims.OrgID) // *gen.TenantDB
doc, err := org.GetDoc(id).One(ctx)
err = org.Tx(ctx, func(tx *gen.TenantTx) error { ... })
```

- Queries about a tenant are methods of `TenantDB` and `TenantTx` only. `DB` and `Tx` have the
  others, such as those that read only shared tables. `TenantDB` has these too.
- `TenantDB` and `TenantTx` have no `ForTenant`. A function that takes one of them cannot
  reach another tenant through it.
- `tx.ForTenant(id)` is there for work on several tenants in one transaction.
- The zero value, `0` or `""`, is an error when a query runs, and nothing is sent. It is what
  remains of an ID that was never set.
- `Queries` and `TenantQueries` are embedded in these types, for functions that should run
  both in and outside a transaction.

`lint` accepts `ForTenant` only in the directories under `tenant_from`:

```json
"tenant_from": ["auth", "jobs"]
```

- Each entry is one directory, relative to `sqlopt.json`, without those below it. Without the
  setting, no directory may use `ForTenant`.
- Tests, in files that end in `_test.go`, may use it everywhere, and so may the directories under
  `allow_dirs`.
- Every use counts, also `f := db.ForTenant` and one through an interface of your own that
  returns a `TenantDB` or `TenantTx`.

Not detected:

- a wrong ID inside a directory under `tenant_from`. Keep these small, and review them;
- a function there that takes an ID from anywhere and returns a `TenantDB`. It gives everyone
  what the setting is meant to prevent;
- files that do not belong to the build on this platform, for example because of a build tag. `lint`
  names those that import the generated package, but does not fail. Set the tags in `GOFLAGS`, as
  for [transactions](#transactions);
- reflection.

The tenant is not bound where sqlopt does not know it: a column with the tenant in a table
under `shared` is an argument like any other, and so is the ID in a query such as `SetOrg` below, for
row-level security.

#### Row-level security

If PostgreSQL chooses the rows of a table itself, sqlopt leaves it to PostgreSQL. A table
needs no entry, and queries no condition, if

- row-level security is enabled in the schema, and there is a policy;
- no policy for everybody is just `true`, or a restrictive policy for all commands limits it.

It counts as a parent whose rows are chosen already, so children without policies are
listed under `through`. A view of such a table needs `security_invoker = true`, because
otherwise the rights of its owner count.

PostgreSQL ignores policies, without an error, for superusers, for roles with `BYPASSRLS` and,
without `FORCE ROW LEVEL SECURITY`, for the owner of the table. `db.Check` finds that out for
the role it is connected with, and also looks for policies of that role that are always true.
**An application that relies on policies must call it.**

If such a table is listed, its policies do not count and the setting does. That is for
defence in depth, and for applications whose role is not subject to the policies.

sqlopt does not judge what a policy says. The tenant can be a setting of the transaction:

```sql
-- name: SetOrg :one
SELECT set_config('app.org_id', CAST(CAST(:org_id AS bigint) AS text), true) AS org_id;
```

With `USING (org_id = current_setting('app.org_id')::bigint)`, a query outside such a
transaction is an error and shows nothing.

## What the database confirms

The generator creates an empty scratch database from the schema file. It never
needs real data. For each query:

1. The query as written is prepared and planned. The types of values and result
   columns come from here.
2. The template with every fragment and explicit parentheses must be the same
   statement as the file. PostgreSQL parses both and prints its own reading. SQLite
   compiles both, and the programs must be equal.
   The same goes for the file with parentheses around every condition and around the
   parts between its ANDs and ORs. So G7 and G8 cannot take something for a
   condition that is none.
3. Every combination of fragments is prepared and planned, with all sort keys and
   with none. Every sort key is also tried alone, in both directions. Types must
   not change.
4. The tables that the database sees must be those that G7 looked at.

## Types

- A single-column primary key gets its own Go type, and so do the columns that
  refer to it: `documents.id` and `favorites.document_id` are both `DocumentID`.
  Keys without a foreign key are named under `types`.
- A value has the type of the column it is compared with or stored in. If sqlopt
  does not recognise the comparison, the value has the plain type, and passing an
  ID needs a visible conversion. A value used for two kinds of keys is an error.
- Numbers written in Go code, such as `db.GetDoc(1, 2)`, fit every ID type. Go
  offers no way to prevent that.
- A result column is a pointer unless it is certain never to be NULL. That takes a
  NOT NULL column that no outer join, UNION or GROUPING SETS can turn into NULL, or
  `count`, `EXISTS`, or `coalesce` with a literal at the end.
- A value may be NULL only if it is stored in nullable columns and used nowhere
  else. Compared with a column, NULL would match nothing.
- A nil slice is an empty array or an empty `bytea`, except where the value may be
  NULL. For a multirange, nil is an error instead, see [Ranges](#ranges).
- `numeric` is a `string`: Go has no decimal type, and a float loses digits.
- `uuid` is the `uuid.UUID` of the standard library. A key that is a `uuid` has a type of
  its own, made with `DocumentID(uuid.New())`. It has the methods for text and JSON, but not
  `Compare`, which `uuid.UUID(id)` has. The zero value is a UUID of zeros and is stored
  like any other, except for a [tenant](#where-the-tenant-comes-from), where it is an error.
- `timestamp` and `date` have no time zone. The clock time of a `time.Time` is
  stored as it is; what comes back is in UTC.
- Types without a Go counterpart are an error where a query uses them.

### JSON

`json` and `jsonb` are `[]byte`. Under `json`, `sqlopt.json` can name a Go type for the
documents in a column, with its import path:

```json
"json": {"documents.meta": "example.com/app/docmeta.Meta"}
```

- Results have a `docmeta.Meta`, or a `*docmeta.Meta` where the column may be NULL.
- A value stored in the column has that type: in `VALUES (...)` of an INSERT, and in
  `SET meta = :meta`. For a nullable column, a nil pointer stores NULL.
- Elsewhere a value stays `[]byte`. In `meta @> :part` it is only a part of a document,
  and a struct would add all its empty fields. An expression such as `meta->'author'`
  stays `[]byte` too, and so does a column of a UNION.
- `gen` reports an error if the column or the type does not exist, or if the package of
  the type uses the generated package, which has to import it. So the type cannot use
  ID types such as `UserID`.
- In SQLite, this works for columns declared as `TEXT`, which are `string` otherwise.

The conversion is that of `encoding/json/v2`. Reading is strict, because whatever the
type cannot hold would be lost when the document is written back:

- A field that the type does not have is an error. So are a name that differs only in
  case, a name that occurs twice, and a value of another type.
- JSON `null` as the whole document is an error, for reading and for storing. It is not
  the same as NULL, and Go would make an empty struct of it.

To add a field while old and new instances of your program run at the same time:

1. Add the field to the type, marked `omitzero`, and deploy that everywhere the column is
   read. The field is not written while it is empty.
2. Then deploy the code that sets it.

What this does not guarantee:

- That the documents already stored fit the type. One that does not is an error when it
  is read.
- That every document stored has the type. sqlopt does not see that a value is stored if
  an expression is around it, as in `SET meta = coalesce(:meta, meta)`,
  `SET (meta, title) = (:meta, :title)` or `INSERT ... SELECT :meta`. The value is `[]byte`
  then.
- That a column of a view has the type. In PostgreSQL, it needs an entry of its own. In
  SQLite, a query that reads the view gets the type of the column behind it; an entry for
  the view counts only for the struct of the view and for values stored through it.
- That a missing field is noticed, or `null` in a field. Go leaves the field empty.
- That a number keeps digits that its Go type cannot hold, such as those of a long
  decimal in a `float64`.
- Any of this for a type with its own `UnmarshalJSON`, inside that method.

### Ranges

The ranges that PostgreSQL brings along have the Go type `pgrange.Range`. If the schema
or a query uses one, the package `pgrange` is generated below your package.

| PostgreSQL | Go |
|---|---|
| `tstzrange`, `tsrange`, `daterange` | `pgrange.Range[time.Time]` |
| `int4range` | `pgrange.Range[int32]` |
| `int8range` | `pgrange.Range[int64]` |
| `numrange` | `pgrange.Range[string]` |

```go
pgrange.Of(from, to)                                             // [from,to)
pgrange.From(from)                                               // [from,)
pgrange.Until(to)                                                // (,to)
pgrange.New(pgrange.Excluding(from), pgrange.Including(to))      // (from,to]
pgrange.New(pgrange.Unbounded[int32](), pgrange.Unbounded[int32]()) // (,)
pgrange.Empty[time.Time]()                                       // empty

lower, upper, ok := period.Bounds() // ok is false for an empty range
from, ok := lower.Value()           // ok is false if there is no lower bound
```

A nullable range is a pointer, like other types. These are errors when a value is sent,
before the database is asked:

- The zero value, of a range or of a bound. A forgotten range must not match every row.
- A range that contains nothing but is not `Empty`, such as `[a,a)`, or `(1,2)` for
  integers. PostgreSQL would store `empty` and forget the bounds, and as a condition,
  `period @> 'empty'` is true for every row. Two times also count as equal if they differ
  by less than PostgreSQL can store.
- A range that ends before it starts.
- A bound of a `numrange` that is not a plain decimal number, `NaN`, `Infinity` or
  `-Infinity`. That excludes `1e3`.

What to know about the values:

- Times are cut off to microseconds, and to the day for `daterange`, like single values. So
  a bound is equal to the same `time.Time` stored in a column of its own.
- PostgreSQL turns ranges of integers and dates into the form `[a,b)`. `[1,3]` comes back
  as `[1,4)`.
- A bound of `infinity`, which is not the same as no bound, is an error when it is read:
  `time.Time` cannot hold it.
- Ranges come as text, and its form depends on the session. Any `TimeZone` works. Reading
  times needs the default `DateStyle`, `ISO`; with another one it is an error, because
  `01-02-2026` could be misread. Sending works with all of them.
- `encoding/json` refuses to write a range or a bound. Write the values of the bounds, in
  the form that you need.

`period @> :at` takes a range, because PostgreSQL gives a value without a type that of the
other side. To look for a point in time, write `period @> :at::timestamptz`.

A multirange, such as `tstzmultirange`, is a slice: `[]pgrange.Range[time.Time]`. So is an
array of ranges, such as `tstzrange[]`. The rules above hold for every range in them.

- PostgreSQL sorts the ranges of a multirange, joins those that touch or overlap, and
  drops empty ones. An array stays as it is.
- A nil slice is NULL where the value may be NULL. Elsewhere it is an error for a
  multirange, because `periods @> '{}'` is true for every row. If a multirange is to
  contain nothing, use an empty slice that is not nil. For an array of ranges, nil is an
  empty array, as for other arrays.
- What is read is nil for NULL, and an empty slice for a multirange or an array without
  ranges.

Not supported are arrays of multiranges, and types made with `CREATE TYPE ... AS RANGE`.

### SQLite

SQLite knows the types of columns, but not those of values and expressions. It also
accepts more than other databases.

- A value has the type of the column it is compared with or stored in, `BETWEEN` and
  `IN (...)` included. After `LIKE`, `GLOB`, `MATCH` and `REGEXP` it is text, after
  `LIMIT` and `OFFSET` an integer. Anything else needs `CAST(:v AS INTEGER)`, or
  another type.
- A result column that is not a column of a table needs `CAST(... AS type) AS name`.
  `count` and `EXISTS` are known. After a UNION every column needs a CAST on both
  sides, because SQLite names the origin of one side only. The same goes for a
  VALUES list with several rows.
- `CAST(x AS BOOLEAN)` leaves a 2 as it is, which Go cannot read as a bool. For a
  result column write a comparison inside: `CAST(x <> 0 AS BOOLEAN)`.
- Declared types that are supported: `INTEGER`, `INT`, `BIGINT`, `SMALLINT` and
  `TINYINT` (all `int64`), `TEXT`, `VARCHAR` and `CHAR`, `REAL`, `DOUBLE` and
  `FLOAT`, `BLOB`, `BOOLEAN`. SQLite has no type for times; see below.
- `NUMERIC` and `DECIMAL` are an error, because SQLite stores such values as floats:
  `12345678901234567.89` becomes `12345678901234568`. Declare an amount of money as
  `INTEGER` and count in the smallest unit, such as cents. `TEXT` keeps all digits too,
  but then SQL sorts `10` before `9`, and `sum` calculates with floats.
- A column can hold values of other types unless its table is `STRICT`. Reading such
  a value is an error.
- `SELECT id, max(x) FROM t` returns a row of NULLs for an empty table. All columns
  next to an aggregate without GROUP BY are pointers, and so are those of views and
  of subqueries that stand for one value.
- A primary key can be NULL in SQLite, unless it is `INTEGER PRIMARY KEY`, or the
  table is `STRICT` or `WITHOUT ROWID`, or it says NOT NULL.
- Names ignore case, in quotes too, and become small letters. Use `created_at`
  rather than `createdAt`. Text in double quotes is always a name.
- SQLite stores NaN as NULL. The driver returns nil for an empty blob.
- Declare text keys as TEXT. In a VARCHAR or CHAR column the driver turns text that
  looks like an RFC 3339 time into a time, and reading it into the Go type of the
  key is an error.
- The generated code keeps prepared statements, because the driver compiles the text of
  every call again. Each connection keeps the 100 texts it used last, also those from
  transactions, which takes 1 to 2 MB in SQLite if all are in use. They are closed with
  the connection. This needs version 0.38.1 of the driver or later; with an older one,
  `Open` is an error.
- After the schema has changed, SQLite compiles a kept statement again by itself. If
  `SELECT *` has more or fewer columns than before, the query is an error. `db.Check` always
  compiles.
- `MATCH` must be answered by an FTS5 table. SQLite also prepares a `MATCH` below `OR` or `NOT`,
  or on another table, but it fails when it runs, so it is an error here.

#### Full-text search

FTS5 tables need no setting:

```sql
CREATE VIRTUAL TABLE entries_fts USING fts5(body, content='entries', content_rowid='id', tokenize='trigram');
```

```sql
-- name: SearchEntries :many
SELECT e.id, e.body
FROM entries e
JOIN entries_fts f ON f.rowid = e.id
WHERE entries_fts MATCH :q
ORDER BY f.rank;
```

- The driver has FTS5 in a package of its own. If the schema has an FTS5 table, importing the
  generated package registers it for every new SQLite connection of the program, also one that
  runs migrations. A program that does not import the generated package has to call
  `sqlite3.AutoExtension(fts5.Register)` itself.
- With `content='entries'`, a column has the type of the column in `entries` with the same
  name, such as `OrgID`, and `rowid` that of the key, `EntryID`, if `content_rowid` is its
  INTEGER PRIMARY KEY.
- Without `content`, or with `content=''`, the columns are text. Those marked `UNINDEXED` can
  hold anything and need a CAST.
- The columns can always be NULL. Select from `entries` to avoid the pointers. `rowid` is never
  NULL, `rank` is without a `MATCH`.
- `bm25`, `highlight` and `snippet` need a CAST, as does the value in `FROM entries_fts(:q)`. Write
  `MATCH :q` instead of the latter.
- The value of `MATCH` is a query in the language of FTS5: an odd `"` in it is an error when it
  runs. To look for what a user has typed, as it is:

  ```sql
  WHERE entries_fts MATCH '"' || replace(CAST(:q AS TEXT), '"', '""') || '"'
  ```

- An INSERT into an FTS5 table cannot have RETURNING, because SQLite returns -1 as the `rowid`.
- The tables in which FTS5 keeps its data, such as `entries_fts_data`, cannot be used.

An index can show the rows of every tenant, so it needs an entry like other tables:

- `"through": {"entries_fts": "rowid"}` if it has `content='entries'` and the key as its
  `content_rowid`. Every use is tied to `entries`, as in the JOIN above.
- `"require": {"entries_fts": "org_id"}` if `org_id` is one of its columns. With `content`, a query
  cannot insert into it or change its `rowid` then: that could be the one of another tenant's row.
- `shared` is rejected where the index is used, if the table under `content` is not shared. The
  same goes for a view of the index, and for an `fts5vocab` table, which shows its words.
- Orders such as `INSERT INTO entries_fts (entries_fts) VALUES ('delete-all')` are about the
  whole index, so they are rejected unless it is shared. Write them in triggers and migrations.

What this does not guarantee:

- That the index is up to date. That is the work of triggers, which
  [the FTS5 documentation](https://sqlite.org/fts5.html#external_content_tables) shows.
- That `rank` tells nothing about other tenants. It depends on how often a word is in the whole
  index.
- That an index without `content` has the same tenants as the table that triggers copy from.

#### Times

A `TEXT` column is a `time.Time` if a constraint makes SQLite reject everything that is not
a time in one fixed format. There is no setting; sqlopt recognises these two constraints:

```sql
CREATE TABLE documents (
  id         INTEGER PRIMARY KEY,
  due_on     TEXT CHECK (due_on IS strftime('%Y-%m-%d', due_on)),
  updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%d %H:%M:%f', 'now'))
             CHECK (updated_at IS strftime('%Y-%m-%d %H:%M:%f', updated_at))
) STRICT;
```

- `updated_at` holds text like `2026-12-26 10:00:00.000`, in UTC, and is cut off to
  milliseconds, the most that the functions of SQLite write. A value in a condition is cut
  off in the same way.
- `due_on` holds the day that the `time.Time` has in its own time zone, as in PostgreSQL.
- What comes back is in UTC. The years 0 to 9999 can be stored; others are an error.
- The constraint needs `IS`. With `=`, any text is accepted, because `strftime` returns NULL
  for text that is no time, and a CHECK accepts NULL. `gen` reports `=` as an error.
- `gen` also reports a `DEFAULT` in another format. `CURRENT_TIMESTAMP` is one: it has no
  milliseconds.
- Columns declared as `DATE`, `DATETIME` or `TIMESTAMP` are an error where a query uses them.
  The driver would guess what their values mean, and read the integer 1000000 as a day in
  1976 BC.
- Reading text in another format is an error, in case the database does not have the
  constraint.

SQL compares such a column as text, so the other side needs the same format. Otherwise
`updated_at >= '2026-12-26T00:00:00'` would leave out all of that day without an error.
`gen` accepts these, and rejects everything else:

- a value, `NULL`, another column of the same kind, or a literal in the same format;
- `strftime('%Y-%m-%d %H:%M:%f', ...)`, or `'%Y-%m-%d'` for days, around any expression;
- `max`, `min`, `coalesce`, `ifnull`, `nullif` and subqueries with one column, if all that
  they can return is in this list.

This covers comparisons, `IS`, `IN`, `BETWEEN`, `CASE`, and `SET column = ...`. `LIKE` is
allowed with any text. What sqlopt does not see:

- A column that goes through a CTE or a subquery in FROM, `||`, a CAST or another function
  than those above, or that is the result of a `CASE`. It is ordinary text then.
- Comparisons inside views and triggers, and those of `USING` and `NATURAL JOIN`.

An expression such as `max(updated_at)` needs `CAST(... AS TEXT)` like any other, and is a
`string` in Go.

To move an existing column to this format, look for text that is not a time first, because
`strftime` turns it into NULL. A number is taken for a Julian day, or is NULL too:

```sql
SELECT * FROM documents WHERE updated_at IS NOT NULL AND strftime('%Y-%m-%d %H:%M:%f', updated_at) IS NULL;
UPDATE documents SET updated_at = strftime('%Y-%m-%d %H:%M:%f', updated_at);
ALTER TABLE documents ADD CONSTRAINT updated_at_format CHECK (updated_at IS strftime('%Y-%m-%d %H:%M:%f', updated_at));
```

`ADD CONSTRAINT` needs a recent SQLite; the one that the driver brings has it.

## Other drivers

`driver` in `sqlopt.json` changes two things in the generated code: the driver name for
`sql.Open`, and the import that registers it. It is for `database/sql` drivers that wrap pgx
and take and return the same values. sqlopt does not check that they do; other drivers, such
as `lib/pq`, are not tested. `gen` and `check` themselves always use pgx. SQLite has no
such setting, because keeping statements depends on how the driver works.

The [AWS Advanced Go Wrapper](https://github.com/aws/aws-advanced-go-wrapper) is tested on
PostgreSQL, not on Aurora; a plugin of the test plays the failover.

- When it changes to another server, the call that notices it returns an error. In a
  transaction, later queries do not run and nothing is committed: `db.Tx` returns that error.
  With the wrapper alone, later statements of the transaction would run on the new
  connection, each committed at once.
- If the commit itself fails in this way, it is unknown whether the rows were stored.
  sqlopt repeats nothing by itself, in or outside a transaction.
- To recognise these errors, list
  `github.com/aws/aws-advanced-go-wrapper/awssql/v2/error_util` under `allow_imports`.
- With its default plugins, it takes a refused write in a `gen.ReadOnly` transaction for a
  sign of a failover. The write still fails, but the error can have no SQLSTATE. On a
  server that is no cluster, the connection then stays unusable; add `plugins=none` to the DSN
  there, for example in development.
- Version 1.2.2 does not quote the values of the DSN. A setting with a space, such as
  `datestyle=ISO, MDY`, does not work; `ISO,MDY` does.

## Imports

`lint`, which `check` includes, reads the imports of the whole module, tests and
files with build tags included. Outside the generated package it rejects:

- `database/sql`, `database/sql/driver`, `unsafe`, `plugin` and `C`;
- the database driver, the one under `driver` too, and the packages it is made of, if they
  can hand out a connection;
- any package of another module that uses `database/sql`, directly or through
  others, and any package that cannot be examined.

`allow_dirs` exempts directories, such as test helpers. `allow_imports` exempts
packages. Code that starts `psql`, speaks the network protocol of the database, or
opens an SQLite file with a library that does not use `database/sql` is not
detected.

## Transactions

`db.Tx(ctx, fn, options...)` commits if `fn` returns nil and rolls back otherwise. Without
options the defaults of the database apply.

If a query in `fn` has failed, `db.Tx` never commits. When `fn` returns nil nevertheless, the
result of `db.Tx` is the error of that query.

- Every error counts, also one that the database does not see, such as a value that cannot be
  read, or a query without any of its filters. Only `gen.ErrNoRows` does not: looking for a
  row and adding it if there is none is common.
- Later queries of the transaction do not run. Their error contains the first one.
- So an expected failure, such as a duplicate key, cannot be handled inside the transaction.
  Write `INSERT ... ON CONFLICT DO NOTHING` instead.
- The queries of a transaction run one at a time, also if several goroutines start them.

An option is a generated constant, and only what the database supports is generated:

| PostgreSQL | |
|---|---|
| `gen.ReadOnly` | changing rows is an error |
| `gen.ReadCommitted` | every query sees what was committed before it started |
| `gen.RepeatableRead` | all queries see the same state |
| `gen.Serializable` | the result is that of running the transactions one after the other, if all of them use it |

| SQLite | |
|---|---|
| `gen.ReadOnly` | every write is an error; alone, it never takes the lock for writing |
| `gen.Immediate` | takes the lock for writing at the start; the default, unless the DSN sets `_txlock` |
| `gen.Exclusive` | also keeps others from reading, except in WAL mode |

- `ReadOnly` can be combined with one of the others. Two different others, or a text that is
  no option, are an error before the transaction starts.
- The names for SQLite are its own. Its transactions are always serializable; what can be
  chosen is when they lock the database.
- There is no `READ UNCOMMITTED`: PostgreSQL accepts it, but runs `READ COMMITTED`.
- With `RepeatableRead` and `Serializable`, a query or the commit can fail with SQLSTATE 40001,
  because of what another transaction did. sqlopt does not run `fn` again by itself, since `fn`
  may do more than run queries. To recognise the error without importing the driver, use
  `errors.As` with an `interface{ SQLState() string }`.
- `ReadOnly` on PostgreSQL still allows what PostgreSQL allows in a `READ ONLY` transaction, such
  as writing to temporary tables and taking advisory locks.

`DB` and `Tx` have the same query methods, so `db.UpdateDoc(...)` compiles inside the
callback of `db.Tx`, but runs outside the transaction. `lint` reads every function
with a parameter of type `*Tx` or `*TenantTx`: callbacks, however they reach `db.Tx`, and named
functions and methods. In them it rejects

- any use of a `DB` or `TenantDB`, also as a field, embedded in another type, or for a nested
  `db.Tx`;
- `*Queries` and `*TenantQueries`, queries that have not run yet, and other transactions, unless they are
  made inside the function. The result of a call counts as made inside if the call
  uses a variable of the function that can hold a transaction.

`tx`, `tx.ForTenant(id)`, and passing `&tx.Queries` to a shared function, are accepted. There is no way to
turn the rule off for one place. What must survive a rollback, such as an audit record,
is best written before or after the transaction, outside the callback.

Not detected:

- a function without a `*Tx` parameter that uses a `DB` itself: `s.load(ctx)` inside a
  callback is accepted, although `load` may use `s.db`;
- calls through an interface or a function value from outside that hide the `DB` and
  return only results;
- `*Queries` in a struct from outside that is copied to a variable first:
  `r := s.repo; r.GetDoc(...)`. A `DB` is found there too.

This check needs types. The module and its tests must compile, with a Go version no
newer than the one that sqlopt was built with. `lint` sees only the files that belong to
the build on this platform, and names each other file that imports the generated package.
Set build tags in `GOFLAGS`, for example `GOFLAGS=-tags=integration`, to read files that
need them. Directories in `allow_dirs` are exempt here as well.

## Forgotten calls

`db.DeleteOrg(1)` compiles, but only `.Exec(ctx)` runs it. In code outside the generated
package, `lint` rejects

- a query that never runs: neither `All`, `One` nor `Exec` is used on what the generated
  method returns, nor on a variable that holds it, and it goes nowhere else. Selecting
  fragments, sort keys, comparing with nil and assigning to `_` do not count;
- a call of `All`, `One`, `Exec`, `db.Tx`, `db.Check` or `gen.Open` that is a statement of its
  own, also after `go` and `defer`: nobody sees its error.

`_, _ = db.DeleteOrg(1).Exec(ctx)` is accepted: a reviewer can see that the error is ignored.
So is `defer db.Close()`.

Not detected:

- a query that goes into a field, a package variable, an interface or a function, or is
  returned, and does not run there;
- a query that runs only on some paths, or that a variable loses to another query:
  `q := db.DeleteOrg(1); q = db.DeleteOrg(2)`, followed by one `q.Exec(ctx)`;
- a query from a function or an interface of your own whose result is not used;
- an error that is assigned and then ignored in another way, for example only logged;
- an UPDATE or DELETE that changes no row. `Exec` returns the number of rows.

As for transactions, `lint` reads only what belongs to the build, and there is no way to turn
the rule off for one place.

## Properties

`Spec.x` is a theorem in [proofs/Spec.lean](proofs/Spec.lean), about one condition,
`Whole.x` is one in [proofs/Query.lean](proofs/Query.lean), about a whole query,
`Nulls.x` is one in [proofs/Nulls.lean](proofs/Nulls.lean), about outer joins, and
`Injection.x` is one in [proofs/Injection.lean](proofs/Injection.lean), about the text that is sent. The
model covers SQL's three-valued logic, so conditions may be NULL. That of whole queries
has every kind of join, subqueries anywhere, common table expressions, `UNION`,
`INTERSECT` and `EXCEPT`, and any function of the rows for aggregates and the like.

| Property | Shown by |
|---|---|
| P1. A required condition holds for every returned row, whatever is selected | `Spec.required_holds` |
| P2. If no condition of a permission group is selected, no row is returned | `Spec.no_permission_no_row` |
| P3. Forgetting a permission never returns more rows (needs G4 and G5) | `Spec.forget_permission`, `Spec.forget_name` |
| The same for the rows of a whole query (needs G3 too) | `Whole.Query.forget`; `Whole.forget_kept` if the query itself has aggregates |
| P4. The n-th placeholder receives the n-th value written in the SQL | `Spec.placeholders_ok` |
| P5. The rendered text, read with SQL precedence, means what the template means | `Spec.text_means_template`; the database confirms every cut |
| P6. No selection that compiles leaves an alias undefined | `Spec.aliases_defined`; every combination is prepared and planned |
| P7. Chosen sort keys keep their order; with a unique key at the end, the order is total | `Spec.picks_in_order`, `Spec.order_total` |
| P8. Code outside the generated package cannot run hand-written SQL | Go types, `internal`, import check |
| P9. The rows of other tenants in the listed tables have no influence on the result (needs G7) | `Whole.Query.same_result`, `Whole.Query.isolated` |
| P10. No outer join makes a result column NULL that is not a pointer in Go, whatever is selected | `Nulls.Query.never_null`; `Nulls.From.filled` for a whole relation |
| P11. No SQL injection: no value that Go code passes to a query has influence on the SQL text | `Injection.same_text`, `Injection.not_injectable` |
| Whoever chooses the values, the fragments and the sort keys can only get one of a finite set of texts, known when the code is generated | `Injection.known_texts` |
| The text consists of strings from the generated code and of placeholders, and the value sent for each placeholder is the one that the query file names there | `Injection.only_placeholders` |

The theorems are about the model. `make model` ties the Go code to it:

- Both render the same random templates and must agree on the text, the sort keys and
  the order of the values.
- Both judge the same random queries. They must agree on G7. What Go accepts under G3
  to G5 must satisfy the condition of `Whole.Query.forget`; Go may reject more.
- Both make the statement for the same random calls of random templates, and must agree on every
  character of the text, on the values, and on whether it is an error.
- Both say which tables outer joins can turn into NULL, for the same random queries, and must
  agree. Only where a comma stands next to other joins, Go may name more tables.

What to know about the theorems on whole queries:

- P9 is about one tenant, and G7 rejects a query that is about two. The model does not cover
  which value that is: see [where the tenant comes from](#where-the-tenant-comes-from).
- P9 is about tables under `require`. For tables under `through` there are random tests on
  the databases but no proof, and row-level security is the work of PostgreSQL.
- P9 is about SELECT. For the rows that an `ON CONFLICT` changes, there is a rule but no proof.
- P3 leaves LIMIT and DISTINCT ON aside: with fewer rows to choose from, they can pick
  another one. It is still a row that the query without LIMIT shows.
  In SQLite, the same goes for a column that is neither in GROUP BY nor in an aggregate:
  `SELECT d.folder, d.id FROM docs d WHERE (...) GROUP BY d.folder` picks one `id` of each
  group. If such a column decides about rows, group by it too.
- If the query itself has aggregates, or subqueries in its select list, P3 is about the rows
  that go into them. The numbers change, and so does the number of rows if a function makes
  rows of them, as in `SELECT generate_series(count(*), 5)`.
- The model reads joins from left to right, and a common table expression as the subquery
  that it names. It has no joins in parentheses, no recursion and no HAVING of its own.

What to know about P10:

- It has a model of its own, with INNER, CROSS, LEFT, RIGHT and FULL joins in any order, in
  parentheses, optional, and with LATERAL; also subqueries, common table expressions and
  GROUP BY. Conditions and expressions can be anything.
- It is about columns that the database traces back to a NOT NULL column of a table. It relies on the
  database for that, and for the NOT NULL.
- It only says that the analysis misses nothing. The analysis may call a column nullable
  that never is NULL: `a LEFT JOIN b ON ... WHERE b.id = 1`.
- These can give NULL too, and are covered by random tests but not by the proof: a side of a
  UNION, ROLLUP and the like, and in SQLite a column next to an aggregate without GROUP BY,
  or out of a subquery that stands for one value. Nor does the proof cover `old` and `new` in
  RETURNING, or recursion.

What to know about P11:

- The model has the calls that generated methods make: setting values, selecting fragments, adding
  sort keys and `Everything`, in any order and number. A test reads all generated code of this
  repository and rejects any other use of a value.
- A value can still make the difference between a statement and an error, for example a range that
  ends before it starts. Nothing is sent then.
- It is about code that uses the generated package. That there is no other way to run SQL is P8,
  which needs `lint` in CI.
- It is about the text. The proof takes for granted that the driver sends values apart from it, as
  pgx and the driver for SQLite do. **pgx does not with `default_query_exec_mode=simple_protocol` in
  the DSN**: it then writes the values into the text itself, and safety depends on its quoting.
  sqlopt does not notice this setting. `exec`, which prepares nothing either, keeps them apart.
- It ends where the database runs a value as SQL. `query_to_xml(:sql, ...)` and `ts_stat(:sql)` of
  PostgreSQL do that, and so does a function of your own with `EXECUTE 'SELECT ' || arg`. sqlopt
  accepts these in a query file. Never pass them a value.

## How the rules are tested

- Every rule has cases that must be rejected and neighbours that must pass.
- Random conditions are read, rendered and compared with the Lean model
  (`make model`). The same test decides independently whether the rules allow the
  condition, and the reader has to agree.
- Random statements are rendered for random selections. The result must be the
  file without the unselected parts, and must pass G7 and G8 again.
- Random conditions run on every database for random selections and sort keys. Rows
  and their order must be what a plain Go evaluation gives.
- Random whole queries run on two databases that differ only in rows of other tenants.
  The results must be equal, and forgetting a permission must not add a row.
- Random queries join parents and children, rightly and wrongly, on two databases that
  differ only in rows of another tenant. What sqlopt accepts must give the same rows. On
  PostgreSQL this also runs with a policy instead of a condition. Random changes must
  leave the rows of the other tenant as they are.
- Small random queries put permissions where they could do harm: below NOT, in outer joins, in
  subqueries that are counted, behind aliases. Many are rejected; those that are
  accepted run on several small databases, and must have the same two properties. The
  columns have random names, such as `offset` or `values`.
- Random INSERT, UPDATE and DELETE statements run on every database. No row of another tenant
  may change or come back, no row may go to another tenant, and forgetting a permission must
  not write a row more.
  `SQLOPT_SCALE=10 make sqlite` runs ten times as many of both.
- Random permission groups run on every database: rows of other tenants never appear,
  no permission gives no row, and forgetting one never adds a row (P1 to P3).
- Random queries whose filters let no row through, and whose other conditions let every row
  through, run on every database. A selection must be an error exactly if a side of a UNION
  has rows that would be gone with every name selected.
- Random queries leave out connections between tables. They run on every database for every
  selection, and rows that do not belong together show which connection is missing. sqlopt
  has to reject these queries and no others.
- Random joins, subqueries and aggregates run on every database: a result column that is not a
  pointer is never NULL. So do the random queries that are compared with the model of P10, with
  joins in any order and nesting.
- Random values of every supported type go through the real driver and back.
  Preparing a statement does not prove that the driver can encode its values. The same tests
  run with the AWS wrapper as the driver.
- Random calls with text such as `' OR TRUE --` run against a driver that records what it
  receives, and on PostgreSQL, which returns the text it has received (`current_query()`). The
  text must be the same for all values, and the values must come back unchanged.
- Random documents are stored in JSON columns in every way that sqlopt recognises, and must
  come back the same. With one unknown field added at a random place, reading them must
  fail and name the field.
- Random multiranges, with ranges out of order, touching or empty, must come back joined
  and in order. PostgreSQL's `unnest` has to give the same ranges.
- Random ranges, also empty ones and those without bounds, are sent and read in sessions
  with different settings for `TimeZone` and `DateStyle`. `lower()`, `upper()` and similar
  functions have to confirm what PostgreSQL has stored.
- Two transactions run against each other for every option, on databases with different
  defaults: what one sees of the other, which writes fail, and which locks are held.
- Random calls, transactions and changes of the schema run on two SQLite databases, one with
  kept statements and one with a new connection for each call. The results must be equal,
  and no kept statement may hold a lock.
- Random transactions run on every database, with queries that fail in different ways and
  callbacks that ignore it. Their rows must be there exactly if nothing has failed.
- Random functions run, and the queries that did not run must be those that `lint` reports.
- Random callbacks run, and what their queries ran on is compared with what `lint`
  reports.
- Random texts are added, changed and deleted, and a full-text search must find the same rows
  as looking at every text in Go.
- Random times are stored in SQLite and compared and sorted by SQL and by Go, with the same
  result. Random comparisons of time columns that `gen` accepts must give the same result
  as after converting both sides with `strftime`.
- Go code that must not compile is compiled, and has to fail for the right reason.
- `make fuzz` feeds arbitrary text: no crash, no endless loop, no lost token.
- `make mutate` breaks the code in one place at a time. The tests must notice
  every change, except those listed with a reason in
  [internal/mutate/equivalent.txt](internal/mutate/equivalent.txt).
  `make mutate-postgres` and `make mutate-sqlite` do the same for the modules of the
  databases.

## Not guaranteed

- That the SQL says what you meant. G10 and G11 find tables that are not connected at all,
  not those that are connected in a wrong way.
- That every forgotten filter is noticed. It is not if another filter is chosen, or if the
  query has a condition with a value that is always there. That can also be a permission
  without markers, `(d.owner_id = :viewer_id OR d.visibility = 'org')`, the tenant of a table that is not
  listed under `require`, or `(:title IS NULL OR d.title = :title)`.
- That the ID passed to `ForTenant` has been verified. sqlopt only limits
  [where that can happen](#where-the-tenant-comes-from).
- That a table under `shared` really belongs to no tenant.
- That a PostgreSQL table without any column is classified. If tables of tenants inherit
  from it, `count(*)` on it counts the rows of all tenants
  ([#39](https://github.com/ken-tunc/sqlopt/issues/39)).
- That a row refers only to rows of its own tenant, if it has the tenant itself: a comment of
  tenant 2 can be stored for a document of tenant 1. No query shows it to tenant 1, but
  only a foreign key over both columns, `(org_id, document_id)`, prevents it.
- That policies of row-level security say what you meant.
- That a database function does not run a value as SQL, and that the driver sends values apart from the
  text if its settings say otherwise. See P11.
- Conditions and aggregates hidden in database functions and triggers, or missing in a view that is listed
  under `require`.
- That a value in the result is the same without a permission. `SELECT (SELECT count(*)
  FROM docs d WHERE (...))` counts fewer documents then.
- That the production database has the schema of the file. `db.Check` prepares
  every query and finds missing tables and columns; it does not see that a column
  has become nullable.
- Anything if the configuration or CI checks are switched off. Protect both with
  a required review.

sqlopt trusts the database, its driver, the Go compiler and Lean's kernel.
