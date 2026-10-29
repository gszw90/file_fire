package websocket

import (
	"file_fire/internal/config"
	"file_fire/internal/repo"
	"file_fire/internal/storage"

	"github.com/google/wire"
)

// ProviderSet provides the Hub; internal/gen wires it.
var ProviderSet = wire.NewSet(ProvideHub)

// ProvideHub is New plus Close as the wire cleanup, so the injector waits for
// upload writers before the database and files close.
func ProvideHub(cfg config.Config, repos *repo.Repos, files *storage.Files, opt Options) (*Hub, func(), error) {
	h, err := NewHub(cfg, repos, files, opt)
	if err != nil {
		return nil, nil, err
	}
	return h, h.Close, nil
}
