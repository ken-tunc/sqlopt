// Command sqlopt-postgres generates Go code from .sql files for PostgreSQL.
//
// The environment variable SQLOPT_DSN names a server where it may create a
// scratch database. It never needs access to real data.
package main

import (
	"context"
	"os"

	"github.com/ken-tunc/sqlopt/internal/cli"
	"github.com/ken-tunc/sqlopt/postgres"
)

func main() {
	os.Exit(cli.Main(context.Background(), postgres.Dialect{DSN: os.Getenv("SQLOPT_DSN")}, os.Args, os.Stdout, os.Stderr))
}
