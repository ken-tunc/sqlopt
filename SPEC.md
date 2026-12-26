# sqlopt specification

This document defines the notation and what sqlopt guarantees. Rules marked
*generator* are enforced when code is generated; the generator is not in this
repository yet.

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

## Rejected at generation time (*generator*)

| Rule | Without it |
|---|---|
| G1. A comment starting with `@` that is not a valid marker | a typo makes an optional condition permanent |
| G2. AND and OR mixed at the level of a marker | the cut would not follow SQL precedence |
| G3. `@opt` inside `NOT`, `NOT IN`, `NOT EXISTS`, `EXCEPT` or an expression, in a CTE used in one of these, or on an OR condition that decides which rows an outer join finds | leaving a condition out can widen the result |
| G4. `@opt` inside an OR, on a condition of an AND or on a JOIN of a subquery | forgetting it widens a permission |
| G5. One name on both an OR condition and anything else | forgetting it can widen the result |
| G6. A part that is always present uses an optional alias | the query breaks when the JOIN is left out |
| G7. A table listed under `require` without its condition, or with an optional one | rows of other tenants become visible |
| G8. UPDATE or DELETE without a required condition that uses a value | every row can change |
| G9. More fragment combinations than can be checked | an unchecked combination fails in production |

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

## Properties

`Spec.x` is a theorem in [proofs/Spec.lean](proofs/Spec.lean). The model covers
SQL's three-valued logic, so conditions may be NULL.

| Property | Shown by |
|---|---|
| P1. A required condition holds for every returned row, whatever is selected | `Spec.required_holds` |
| P2. If no condition of a permission group is selected, no row is returned | `Spec.no_permission_no_row` |
| P3. Forgetting a permission never returns more rows (needs G4 and G5) | `Spec.forget_permission`, `Spec.forget_name` |
| P4. The n-th placeholder receives the n-th value written in the SQL | `Spec.placeholders_ok` |
| P5. The rendered text, read with SQL precedence, means what the template means | `Spec.text_means_template`; *generator*: the database confirms every cut |
| P6. No selection that compiles leaves an alias undefined | `Spec.aliases_defined`; *generator*: every combination is prepared |
| P7. Chosen sort keys keep their order; with a unique key at the end, the order is total | `Spec.picks_in_order`, `Spec.order_total` |
| P8. Code outside the generated package cannot run hand-written SQL | *generator*: Go types, `internal`, import check |

The theorems are about the model. `make model` ties the Go renderer to it: both
render the same random templates and must agree on the text, the sort keys and
the order of the values.

## Not guaranteed

- That the SQL says what you meant.
- That a forgotten filter outside a permission group keeps the result small.
  Only required conditions are always there.
- Conditions hidden in views and database functions.
- Anything if the configuration or CI checks are switched off. Protect both with
  a required review.

sqlopt trusts the database, its driver, the Go compiler and Lean's kernel.
