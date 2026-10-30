//go:build wireinject

package gen

import (
	"errors"
	"io/fs"

	"file_fire/internal/app"
	"file_fire/internal/config"
	"file_fire/internal/repo"
	"file_fire/internal/route"
	"file_fire/internal/service"
	"file_fire/internal/websocket"

	"github.com/google/wire"
)

// NewApp builds the App: exclusive data directory → database and migrations
// → repositories → websocket hub (startup recovery) → services → router.
// cleanup stops the App, then closes the hub, database and data directory.
func NewApp(cfg config.Config, opt websocket.Options, web fs.FS) (*app.App, func(), error) {
	wire.Build(
		provideFiles,
		provideDB,
		repo.ProviderSet,
		websocket.ProviderSet,
		service.ProviderSet,
		route.NewRouter,
		app.ProviderSet,
	)
	return nil, nil, errors.New("Wire injector must be generated before use")
}
