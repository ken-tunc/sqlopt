# Lean (see proofs/lean-toolchain) must be on PATH for prove and model.
CASES ?= 200000

test:
	go vet ./...
	go test ./...

# Check the proofs, and that they use no sorry and no axiom beyond Lean's own.
prove:
	mkdir -p proofs/build
	cd proofs && lean -o build/Spec.olean -c build/Spec.c Spec.lean
	cd proofs && LEAN_PATH=build lean Axioms.lean > build/axioms.txt
	diff proofs/axioms.expected proofs/build/axioms.txt

# Compare the Go renderer with the proved model on random templates.
model: prove
	cd proofs && LEAN_PATH=build lean -c build/Oracle.c Oracle.lean
	cd proofs && leanc -O2 -o build/oracle build/Spec.c build/Oracle.c
	SQLOPT_ORACLE=$(CURDIR)/proofs/build/oracle SQLOPT_CASES=$(CASES) go test -count=1 -run TestAgainstModel -v ./internal/rt

.PHONY: test prove model
