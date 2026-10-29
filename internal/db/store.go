// Package db opens SQLite through GORM and applies the embedded SQL
// migrations. Queries live in the repo package.
package db

import (
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"net/url"
	"slices"

	"github.com/glebarez/sqlite" // pure-Go GORM driver over modernc SQLite; registers "sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Open opens SQLite with one connection and per-connection pragmas (no
// foreign keys: relations are maintained by the service), then applies the
// embedded migrations in order (user_version tracks the last one). The
// schema is hand-written SQL, never GORM AutoMigrate, so it stays free of
// constraints and keeps its ISO-8601 text times and touch triggers.
func Open(path string) (*gorm.DB, error) {
	q := url.Values{}
	for _, p := range []string{"busy_timeout(5000)", "synchronous(FULL)", "journal_mode(WAL)"} {
		q.Add("_pragma", p)
	}
	g, err := gorm.Open(sqlite.Open("file:"+path+"?"+q.Encode()), &gorm.Config{
		Logger:                 logger.Discard,
		SkipDefaultTransaction: true, // every multi-statement change already runs in an explicit transaction
	})
	if err != nil {
		return nil, err
	}
	conn, err := g.DB()
	if err != nil {
		return nil, err
	}
	// ponytail: one connection serialises all SQL; add a read pool only if SC-004 measurements demand it.
	conn.SetMaxOpenConns(1)
	conn.SetConnMaxLifetime(0)
	conn.SetConnMaxIdleTime(0)
	var mode string
	if err := conn.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		conn.Close()
		return nil, fmt.Errorf("store: WAL not enabled (mode=%q): %v", mode, err)
	}
	if err := migrate(conn); err != nil {
		conn.Close()
		return nil, err
	}
	return g, nil
}

// Close closes the connection behind g.
func Close(db *gorm.DB) error {
	conn, err := db.DB()
	if err != nil {
		return err
	}
	return conn.Close()
}

func migrate(conn *sql.DB) error {
	names, err := fs.Glob(migrationFS, "migrations/*.sql")
	if err != nil {
		return err
	}
	slices.Sort(names)
	var version int
	if err := conn.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(names) {
		return fmt.Errorf("store: database schema version %d is newer than this program (%d)", version, len(names))
	}
	for i := version; i < len(names); i++ {
		body, err := migrationFS.ReadFile(names[i])
		if err != nil {
			return err
		}
		tx, err := conn.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(string(body)); err != nil {
			tx.Rollback()
			return fmt.Errorf("store: migration %s: %w", names[i], err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}
