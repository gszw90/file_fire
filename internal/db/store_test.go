package db

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"file_fire/internal/model"
)

func column(t *testing.T, d *sql.DB, q string, args ...any) []string {
	rows, err := d.Query(q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		rows.Scan(&v)
		out = append(out, v)
	}
	return out
}

func TestStoreMigrationsAndCommonColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.sqlite")
	g, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	Close(g)
	g, err = Open(path) // reopen: no re-run
	if err != nil {
		t.Fatal(err)
	}
	defer Close(g)
	db, _ := g.DB()
	var v int
	db.QueryRow("PRAGMA user_version").Scan(&v)
	if v != 4 {
		t.Fatalf("user_version %d", v)
	}
	tables := column(t, db, `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	if len(tables) != 11 {
		t.Fatalf("tables %v", tables)
	}
	for _, tbl := range tables {
		cols := column(t, db, `SELECT name FROM pragma_table_info(?)`, tbl)
		for _, c := range []string{"id", "created_at", "updated_at"} {
			if !slices.Contains(cols, c) {
				t.Errorf("%s lacks %s", tbl, c)
			}
		}
		var fks int
		db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_list(?)`, tbl).Scan(&fks)
		if fks != 0 {
			t.Errorf("%s has foreign keys", tbl)
		}
	}
	var checks int
	db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE sql LIKE '%CHECK%' OR sql LIKE '%NOT NULL%' OR sql LIKE '%UNIQUE%'`).Scan(&checks)
	if checks != 0 {
		t.Fatal("schema must not validate fields")
	}
	db.Exec(`INSERT INTO users (id, credential_hash, nickname, created_at, updated_at) VALUES ('u', 'h', 'n', '2000-01-01T00:00:00.000Z', '2000-01-01T00:00:00.000Z')`)
	db.Exec(`UPDATE users SET nickname = 'm' WHERE id = 'u'`)
	var updated sql.Null[string]
	db.QueryRow(`SELECT updated_at FROM users WHERE id = 'u'`).Scan(&updated)
	if !updated.Valid || updated.V <= "2000-01-01T00:00:00.000Z" || len(updated.V) != len(model.TimeLayout)-5 {
		t.Fatalf("updated_at not maintained as ISO text: %v", updated)
	}
	var mode string
	db.QueryRow("PRAGMA journal_mode").Scan(&mode)
	if mode != "wal" {
		t.Fatalf("journal_mode %s", mode)
	}
}
