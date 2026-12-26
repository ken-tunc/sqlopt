package rt

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
)

// This file is for SQLite, whose driver compiles the text of every call again.

// maxIdle is how many prepared statements a connection keeps between calls. In
// SQLite one takes 10 to 20 KB.
const maxIdle = 100

var errDriver = errors.New("sqlopt: this version of the database driver is not supported; update it")

// Open is sql.Open, but every connection keeps the statements it has prepared,
// for later calls with the same text. The pool cannot do that itself: inside a
// transaction, preparing on the pool can wait for the transaction to end.
func Open(name, dsn string) (*sql.DB, error) {
	found, err := sql.Open(name, dsn) // the only way to find a driver by its name
	if err != nil {
		return nil, err
	}
	defer found.Close()
	d, ok := found.Driver().(driver.DriverContext)
	if !ok {
		return nil, errDriver
	}
	c, err := d.OpenConnector(dsn)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(connector{c}), nil
}

type connector struct{ driver.Connector }

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	inner, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	dc, ok := inner.(driverConn)
	if !ok {
		inner.Close()
		return nil, errDriver
	}
	return &conn{driverConn: dc, idle: map[string]*stmt{}}, nil
}

// driverConn is what database/sql may use of the driver's connection. It has no
// ExecContext, so that statements without values are prepared and kept as well.
type driverConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.SessionResetter
	driver.Validator
}

// conn is one connection with its statements. It needs no lock: database/sql
// uses a connection and its statements from one goroutine at a time.
type conn struct {
	driverConn
	idle  map[string]*stmt // by text, without those in use
	clock int
}

func (c *conn) PrepareContext(ctx context.Context, text string) (driver.Stmt, error) {
	if ctx.Value(anew{}) != nil {
		return c.driverConn.PrepareContext(ctx, text)
	}
	if s := c.idle[text]; s != nil {
		delete(c.idle, text)
		return s, nil
	}
	inner, err := c.driverConn.PrepareContext(ctx, text)
	if err != nil {
		return nil, err
	}
	ds, ok := inner.(driverStmt)
	if !ok {
		inner.Close()
		return nil, errDriver
	}
	return &stmt{driverStmt: ds, conn: c, text: text}, nil
}

// Close closes the statements first, because SQLite does not close a connection
// that has any. Their errors come back from there.
func (c *conn) Close() error {
	for _, s := range c.idle {
		s.driverStmt.Close()
	}
	return c.driverConn.Close()
}

type driverStmt interface {
	driver.Stmt
	driver.StmtExecContext
	driver.StmtQueryContext
	driver.NamedValueChecker
}

// stmt is a prepared statement that one call uses at a time.
type stmt struct {
	driverStmt
	conn *conn
	text string
	used int // conn.clock at the end of the last call
}

// Close ends a call. It keeps the statement and closes the one that was not used
// for the longest time if there are too many.
func (s *stmt) Close() error {
	c := s.conn
	if c.idle[s.text] != nil { // two calls in a transaction overlapped
		return s.driverStmt.Close()
	}
	c.clock++
	s.used = c.clock
	c.idle[s.text] = s
	if len(c.idle) <= maxIdle {
		return nil
	}
	oldest := s
	for _, other := range c.idle {
		if other.used < oldest.used {
			oldest = other
		}
	}
	delete(c.idle, oldest.text)
	return oldest.driverStmt.Close()
}

func (s *stmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	inner, err := s.driverStmt.QueryContext(ctx, args)
	if err != nil {
		return nil, err
	}
	r, ok := inner.(driver.RowsColumnScanner)
	if !ok {
		inner.Close()
		return nil, errDriver
	}
	return &rows{RowsColumnScanner: r}, nil
}

// rows reads the first row before it tells the columns. If the schema has
// changed, SQLite compiles a statement again when it runs, and SELECT * can have
// other columns afterwards. With the old number of columns, Scan would not
// notice that and could put values into the wrong fields.
type rows struct {
	driver.RowsColumnScanner
	started bool
	ahead   bool // the first row was read, with this result
	first   error
}

// Columns is called by database/sql before the first row, and again to describe
// an error of Scan.
func (r *rows) Columns() []string {
	if !r.started {
		r.started, r.ahead = true, true
		r.first = r.RowsColumnScanner.NextRow()
	}
	return r.RowsColumnScanner.Columns()
}

func (r *rows) NextRow() error {
	if r.ahead {
		r.ahead = false
		return r.first
	}
	return r.RowsColumnScanner.NextRow()
}
