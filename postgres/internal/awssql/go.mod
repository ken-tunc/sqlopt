// A module of its own, so that the wrapper is no dependency of sqlopt.
module github.com/ken-tunc/sqlopt/postgres/internal/awssql

go 1.27.0

replace (
	github.com/ken-tunc/sqlopt => ../../..
	github.com/ken-tunc/sqlopt/examples/postgres => ../../../examples/postgres
	github.com/ken-tunc/sqlopt/postgres => ../..
)

require (
	github.com/aws/aws-advanced-go-wrapper/awssql/v2 v2.2.0
	github.com/aws/aws-advanced-go-wrapper/pgx-driver v1.2.2
	github.com/jackc/pgx/v5 v5.14.0
	github.com/ken-tunc/sqlopt v0.0.0
	github.com/ken-tunc/sqlopt/examples/postgres v0.0.0
	github.com/ken-tunc/sqlopt/postgres v0.0.0
)

require (
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.4 // indirect
	github.com/nicksnyder/go-i18n/v2 v2.6.1 // indirect
	golang.org/x/sync v0.23.0 // indirect
	golang.org/x/text v0.42.0 // indirect
)
