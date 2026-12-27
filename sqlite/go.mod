module github.com/ken-tunc/sqlopt/sqlite

go 1.27.0

require (
	github.com/ken-tunc/sqlopt v0.0.0
	github.com/ncruces/go-sqlite3 v0.39.0
)

require (
	github.com/ncruces/go-sqlite3-wasm/v6 v6.8.35500 // indirect
	github.com/ncruces/julianday v1.0.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
)

// For development. .github/release.sh removes this from released versions.
replace github.com/ken-tunc/sqlopt => ../
