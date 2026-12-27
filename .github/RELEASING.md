# Releasing

1. Label the merged pull requests `breaking`, `enhancement` or `bug`; the release notes are
   sorted by them. A `breaking` one needs a new minor version, and its description says
   what users have to change.
2. Run the workflow [Release](https://github.com/ken-tunc/sqlopt/actions/workflows/release.yml)
   on `main` with the version, such as `v0.1.0`.
3. It tries the release in an empty project, then waits for an approval. After that, there
   is no way back: the Go proxy and the checksum database keep a version forever.
4. It pushes the tags, installs the version from the public proxy and writes the notes.

The three modules always have the same version, because `postgres` and `sqlite` use internal
packages of the core. Their `go.mod` on `main` points to the core next to them, which
`go install` refuses. So the tags are on a commit outside `main` that differs in `go.mod`
and `go.sum` only; [release.sh](release.sh) makes it.

## A bad release

Never move or delete a tag. Fix the problem and release the next version. To warn users of
the bad one, add this to all three `go.mod` files before that:

```
retract v0.1.0 // Why nobody should use it.
```

Report a hole in the safety, such as rows of other tenants in a result, as a security
advisory too.

## Settings of the repository

- Environment `release` with a required reviewer. The workflow refuses to run without one.
- Immutable releases.
- A ruleset that forbids to update or delete the tags `v*`, `postgres/v*` and `sqlite/v*`.
- Private vulnerability reporting.
