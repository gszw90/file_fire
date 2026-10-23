// Package gen wires the application with Google Wire. wire.go is the
// injector spec; wire_gen.go is generated: run `wire ./internal/gen`
// after changing either.
package gen

import (
	"file_fire/internal/config"
	"file_fire/internal/db"
	"file_fire/internal/repo"
	"file_fire/internal/storage"
	"file_fire/internal/websocket"

	"gorm.io/gorm"
)

// provideFiles takes the exclusive data directory.
func provideFiles(cfg config.Config) (*storage.Files, func(), error) {
	f, err := storage.Open(cfg.DataDir)
	if err != nil {
		return nil, nil, err
	}
	return f, f.Close, nil
}

// provideDB opens the database and runs migrations.
func provideDB(files *storage.Files) (*gorm.DB, func(), error) {
	d, err := db.Open(files.DBPath())
	if err != nil {
		return nil, nil, err
	}
	return d, func() { db.Close(d) }, nil
}

// provideHub runs startup recovery; cleanup waits for upload writers.
func provideHub(cfg config.Config, r *repo.Repos, files *storage.Files, opt websocket.Options) (*websocket.Hub, func(), error) {
	h, err := websocket.NewHub(cfg, r, files, opt)
	if err != nil {
		return nil, nil, err
	}
	return h, h.Close, nil
}
