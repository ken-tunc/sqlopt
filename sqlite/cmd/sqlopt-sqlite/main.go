// Command sqlopt-sqlite generates Go code from .sql files for SQLite.
package main

import (
	"context"
	"os"

	"github.com/ken-tunc/sqlopt/internal/cli"
	"github.com/ken-tunc/sqlopt/sqlite"
)

func main() {
	os.Exit(cli.Main(context.Background(), sqlite.Dialect{}, os.Args, os.Stdout, os.Stderr))
}
