# Lean (see proofs/lean-toolchain) must be on PATH for prove and model.
CASES ?= 200000

test:
	go vet ./...
	go test ./...

# Check the proofs, and that they use no sorry and no axiom beyond Lean's own.
prove:
	mkdir -p proofs/build
	cd proofs && lean -o build/Spec.olean -c build/Spec.c Spec.lean
	cd proofs && LEAN_PATH=build lean -o build/Query.olean -c build/Query.c Query.lean
	cd proofs && LEAN_PATH=build lean -o build/Nulls.olean -c build/Nulls.c Nulls.lean
	cd proofs && LEAN_PATH=build lean -o build/Injection.olean -c build/Injection.c Injection.lean
	cd proofs && LEAN_PATH=build lean Axioms.lean > build/axioms.txt
	diff proofs/axioms.expected proofs/build/axioms.txt

# Compare Go with the proved models: the renderer on random templates, the exact
# statements after random calls, and reading plus rendering on random SQL.
model: prove
	cd proofs && LEAN_PATH=build lean -c build/Oracle.c Oracle.lean
	cd proofs && leanc -O2 -o build/oracle build/Spec.c build/Query.c build/Nulls.c build/Injection.c build/Oracle.c
	SQLOPT_ORACLE=$(CURDIR)/proofs/build/oracle SQLOPT_CASES=$(CASES) go test -count=1 -run TestAgainstModel -v ./internal/rt ./internal/query

# Break the code in one place at a time; the tests must notice every change.
mutate:
	go run ./internal/mutate -equivalent internal/mutate/equivalent.txt ./internal/rt ./internal/query ./internal/schema ./internal/check ./internal/gen ./internal/cli ./internal/coverage ./internal/txuse

# Look for input that crashes the reader or breaks a rule after rendering.
FUZZTIME ?= 60s
fuzz:
	go test -run '^$$' -fuzz FuzzParse -fuzztime $(FUZZTIME) ./internal/query

# The targets below need SQLOPT_DSN, a PostgreSQL server where databases can be
# created, such as postgres://user:password@localhost/postgres.
PG = cd postgres && go run ./cmd/sqlopt-postgres

need-dsn:
	@test -n "$$SQLOPT_DSN" || { echo "SQLOPT_DSN is not set"; exit 1; }

# Write the generated code of the examples and of the round-trip tests again.
generate: need-dsn generate-sqlite
	$(PG) gen internal/roundtrip/sqlopt.json
	$(PG) gen internal/rowsecurity/sqlopt.json
	$(PG) gen internal/awssql/sqlopt.json
	$(PG) gen ../examples/postgres/sqlopt.json

# With SQLOPT_SCALE=10, "make postgres" and "make sqlite" run ten times as many
# small random queries.
postgres: need-dsn
	cd postgres && go vet ./... && go test ./...
	$(PG) check internal/roundtrip/sqlopt.json
	$(PG) check internal/rowsecurity/sqlopt.json
	$(PG) check ../examples/postgres/sqlopt.json
	cd examples/postgres && go vet ./... && go test ./...

# Run the generated code on the AWS wrapper around pgx. It is a module of its own,
# and -count=1 because go does not see that it runs the tests of other packages.
awssql: need-dsn
	$(PG) check internal/awssql/sqlopt.json
	cd postgres/internal/awssql && go vet ./... && go test -count=1 ./...

mutate-postgres: need-dsn
	cd postgres && go run github.com/ken-tunc/sqlopt/internal/mutate .

LITE = cd sqlite && go run ./cmd/sqlopt-sqlite

sqlite:
	cd sqlite && go vet ./... && go test ./...
	cd sqlite && go test -race -run TestConcurrentReuse .
	$(LITE) check internal/roundtrip/sqlopt.json
	$(LITE) check ../examples/sqlite/sqlopt.json
	cd examples/sqlite && go vet ./... && go test ./...

generate-sqlite:
	$(LITE) gen internal/roundtrip/sqlopt.json
	$(LITE) gen ../examples/sqlite/sqlopt.json

mutate-sqlite:
	cd sqlite && go run github.com/ken-tunc/sqlopt/internal/mutate .

# Count which statements the tests of all modules run. "make -j3 cover" runs the
# modules at the same time.
COVER ?= $(CURDIR)/coverage
PROFILE = go test -count=1 -coverpkg=github.com/ken-tunc/sqlopt/... -coverprofile=$(COVER)

cover: cover-core cover-postgres cover-sqlite
	go run ./internal/coverage $(COVER)

cover-core:
	mkdir -p $(COVER)
	$(PROFILE)/core.out ./...

cover-postgres: need-dsn
	mkdir -p $(COVER)
	cd postgres && $(PROFILE)/postgres.out ./...

cover-sqlite:
	mkdir -p $(COVER)
	cd sqlite && $(PROFILE)/sqlite.out ./...

.PHONY: cover cover-core cover-postgres cover-sqlite test prove model mutate fuzz need-dsn generate postgres awssql mutate-postgres sqlite generate-sqlite mutate-sqlite
