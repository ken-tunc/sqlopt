// Command sqlopt-postgres generates Go code from .sql files for PostgreSQL.
//
// The environment variable SQLOPT_DSN names a server where it may create a
// scratch database. It never needs access to real data.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/ken-tunc/sqlopt/internal/cli"
	"github.com/ken-tunc/sqlopt/postgres"
)

func main() {
	// Cancelling, unlike being killed, removes the scratch database.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop) // a second signal kills
	os.Exit(cli.Main(ctx, postgres.Dialect{DSN: os.Getenv("SQLOPT_DSN")}, os.Args, os.Stdout, os.Stderr))
}
