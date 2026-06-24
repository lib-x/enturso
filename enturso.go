// Package enturso provides an ent ORM adapter for Turso's Go database/sql
// driver.
package enturso

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	turso "turso.tech/database/tursogo"
)

const (
	// DriverName is the database/sql driver name registered by tursogo.
	DriverName = "turso"

	// EntDialect is the ent SQL dialect used for Turso databases.
	EntDialect = dialect.SQLite
)

// Option configures the underlying database/sql pool.
type Option func(*options)

type options struct {
	maxOpenConns       int
	maxOpenConnsSet    bool
	maxIdleConns       int
	maxIdleConnsSet    bool
	connMaxLifetime    time.Duration
	connMaxLifetimeSet bool
	connMaxIdleTime    time.Duration
	connMaxIdleTimeSet bool
}

// WithMaxOpenConns sets the maximum number of open connections.
//
// In-memory databases are always capped to one open connection because each
// connection owns a separate transient database.
func WithMaxOpenConns(n int) Option {
	return func(o *options) {
		o.maxOpenConns = n
		o.maxOpenConnsSet = true
	}
}

// WithMaxIdleConns sets the maximum number of idle connections.
//
// In-memory databases keep one idle connection so the transient database is
// not discarded between operations.
func WithMaxIdleConns(n int) Option {
	return func(o *options) {
		o.maxIdleConns = n
		o.maxIdleConnsSet = true
	}
}

// WithConnMaxLifetime sets the maximum amount of time a connection may be
// reused.
func WithConnMaxLifetime(d time.Duration) Option {
	return func(o *options) {
		o.connMaxLifetime = d
		o.connMaxLifetimeSet = true
	}
}

// WithConnMaxIdleTime sets the maximum amount of time a connection may remain
// idle.
func WithConnMaxIdleTime(d time.Duration) Option {
	return func(o *options) {
		o.connMaxIdleTime = d
		o.connMaxIdleTimeSet = true
	}
}

// Open opens a Turso database and returns an ent-compatible SQLite driver.
func Open(dsn string, opts ...Option) (*entsql.Driver, error) {
	return OpenContext(context.Background(), dsn, opts...)
}

// OpenContext opens a Turso database, verifies it with PingContext, and returns
// an ent-compatible SQLite driver.
func OpenContext(ctx context.Context, dsn string, opts ...Option) (*entsql.Driver, error) {
	connector, err := turso.NewConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("enturso: create connector for %q: %w", dsn, err)
	}
	db := sql.OpenDB(foreignKeysConnector{Connector: connector})
	applyOptions(db, dsn, opts...)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("enturso: ping %q: %w", dsn, err)
	}
	return newDriver(db), nil
}

// OpenDB wraps an existing database/sql pool as an ent-compatible SQLite
// driver.
//
// This is useful for Turso sync databases opened with
// tursogo.NewTursoSyncDb(...).Connect(ctx).
func OpenDB(db *sql.DB, opts ...Option) *entsql.Driver {
	applyOptions(db, "", opts...)
	return newDriver(db)
}

// NewDriver is an alias for OpenDB.
func NewDriver(db *sql.DB, opts ...Option) *entsql.Driver {
	return OpenDB(db, opts...)
}

func newDriver(db *sql.DB) *entsql.Driver {
	return entsql.OpenDB(EntDialect, db)
}

func applyOptions(db *sql.DB, dsn string, opts ...Option) {
	o := options{}
	for _, opt := range opts {
		opt(&o)
	}
	if isMemoryDSN(dsn) {
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
	} else {
		if o.maxOpenConnsSet {
			db.SetMaxOpenConns(o.maxOpenConns)
		}
		if o.maxIdleConnsSet {
			db.SetMaxIdleConns(o.maxIdleConns)
		}
	}
	if o.connMaxLifetimeSet {
		db.SetConnMaxLifetime(o.connMaxLifetime)
	}
	if o.connMaxIdleTimeSet {
		db.SetConnMaxIdleTime(o.connMaxIdleTime)
	}
}

func isMemoryDSN(dsn string) bool {
	path := dsn
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	return path == "" || path == ":memory:" || strings.HasPrefix(path, "file::memory:")
}

type foreignKeysConnector struct {
	driver.Connector
}

func (c foreignKeysConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	if err := enableForeignKeys(ctx, conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func enableForeignKeys(ctx context.Context, conn driver.Conn) error {
	if execer, ok := conn.(driver.ExecerContext); ok {
		_, err := execer.ExecContext(ctx, "PRAGMA foreign_keys=ON", nil)
		if err != nil {
			return fmt.Errorf("enturso: enable foreign keys: %w", err)
		}
		return nil
	}
	stmt, err := conn.Prepare("PRAGMA foreign_keys=ON")
	if err != nil {
		return fmt.Errorf("enturso: prepare foreign keys pragma: %w", err)
	}
	defer stmt.Close()
	if execer, ok := stmt.(driver.StmtExecContext); ok {
		_, err := execer.ExecContext(ctx, nil)
		if err != nil {
			return fmt.Errorf("enturso: enable foreign keys: %w", err)
		}
		return nil
	}
	_, err = stmt.Exec(nil)
	if err != nil {
		return fmt.Errorf("enturso: enable foreign keys: %w", err)
	}
	return nil
}
