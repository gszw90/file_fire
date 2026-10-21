// Package websocket owns everything realtime: the wire protocol
// (message.go), page connections and their frame loop (connection.go,
// conn.go), per-room connection management and presence (room.go,
// snapshot.go), broadcasts, ownership elections, room lifecycle, startup
// recovery, upload batch state and the client commands (command.go). The
// service package uses the Hub for anything that touches that state.
package websocket

import (
	"context"
	"crypto/rand"
	"log/slog"
	"math/big"
	"sync"
	"sync/atomic"
	"time"

	"file_fire/internal/config"
	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/repo"
	"file_fire/internal/storage"

	"gorm.io/gorm"
)

// Fixed product rules (FR-045); deliberately not configurable.
const (
	NominationDuration = time.Minute
	VotingDuration     = 5 * time.Minute
	MaxElectionRounds  = 3
	BanDuration        = time.Hour
)

// Options are test seams; zero values use real time and crypto/rand.
type Options struct {
	Now    func() time.Time
	Pick   func(n int) int // uniform index in [0,n)
	Logger *slog.Logger
	// NoTimers disables precise deadline timers so tests drive time via CheckRoom/Sweep.
	NoTimers bool
	// AfterPublishRename runs after an upload's file is renamed into place and
	// before its database commit (crash/race tests only).
	AfterPublishRename func()
}

// Hub owns the realtime state of rooms and connections.
//
// Lock order: Room.mu → Hub.mu → Conn.mu. Never take a room lock while
// holding Hub.mu, a Conn lock or an open transaction/rows.
type Hub struct {
	cfg   config.Config
	repo  *repo.Repos
	files *storage.Files
	now   func() time.Time
	pick  func(int) int
	log   *slog.Logger

	noTimers bool

	mu        sync.Mutex
	rooms     map[string]*Room
	conns     map[string]*Conn
	userConns map[string]map[*Conn]struct{}
	// failed-publish files whose removal failed; retried by the sweeper.
	pendingDeletes map[string]struct{}

	ready     atomic.Bool
	stopping  atomic.Bool
	stopOnce  sync.Once
	closeOnce sync.Once
}

// New runs startup recovery over the repositories and files. The caller owns
// (and closes) both; the hub is not ready until Start.
func New(cfg config.Config, r *repo.Repos, files *storage.Files, opt Options) (*Hub, error) {
	h := &Hub{
		cfg: cfg, repo: r, files: files,
		now:            opt.Now,
		pick:           opt.Pick,
		log:            opt.Logger,
		noTimers:       opt.NoTimers,
		rooms:          map[string]*Room{},
		conns:          map[string]*Conn{},
		userConns:      map[string]map[*Conn]struct{}{},
		pendingDeletes: map[string]struct{}{},
	}
	if h.now == nil {
		h.now = time.Now
	}
	if h.pick == nil {
		h.pick = cryptoPick
	}
	if h.log == nil {
		h.log = slog.Default()
	}
	if err := h.recover(); err != nil {
		return nil, err
	}
	return h, nil
}

// InTx runs fn with repositories bound to one transaction. fn must only use
// tx: the pool has one connection, so using other repositories would deadlock.
func (h *Hub) InTx(fn func(tx *repo.Repos) error) error {
	return apperr.Storage(h.repo.Room.Transaction(context.Background(), func(tx *gorm.DB) error { return fn(repo.NewRepos(tx)) }))
}

// Start marks the hub ready; the application runs maintenance separately.
func (h *Hub) Start() { h.ready.Store(true) }

func (h *Hub) Ready() bool { return h.ready.Load() && !h.stopping.Load() }

func (h *Hub) Config() config.Config { return h.cfg }

func (h *Hub) Now() time.Time { return h.now() }

// MessageTime is now at the stored (millisecond) precision, so acks match history.
func (h *Hub) MessageTime() time.Time { return h.now().UTC().Truncate(time.Millisecond) }

// User returns the user, or unauthenticated when it no longer exists.
func (h *Hub) User(id string) (dto.User, error) {
	u, err := h.repo.User.ByID(id)
	if err != nil {
		return dto.User{}, err
	}
	if u == nil {
		return dto.User{}, apperr.Err(apperr.ApiErrCodeUnauthenticated, "身份无效")
	}
	return dto.User{UserID: u.ID, Nickname: u.Nickname}, nil
}

// Stop refuses new work, closes realtime connections and cancels transfers.
// HTTP handlers may still be finishing; call Close after the server stops.
func (h *Hub) Stop() {
	h.stopOnce.Do(func() {
		h.stopping.Store(true)
		h.mu.Lock()
		conns := make([]*Conn, 0, len(h.conns))
		for _, c := range h.conns {
			conns = append(conns, c)
		}
		rooms := h.roomList()
		h.mu.Unlock()
		for _, c := range conns {
			h.Disconnect(c)
		}
		for _, rt := range rooms {
			rt.mu.Lock()
			rt.cancelAll()
			rt.mu.Unlock()
		}
	})
}

// Close stops the hub and waits for upload writers;
// the caller must also stop maintenance before closing the database and files.
func (h *Hub) Close() {
	h.Stop()
	h.closeOnce.Do(func() {
		h.mu.Lock()
		rooms := h.roomList()
		h.mu.Unlock()
		for _, rt := range rooms {
			rt.writers.Wait()
		}
	})
}

// roomList snapshots the room runtimes (h.mu held).
func (h *Hub) roomList() []*Room {
	out := make([]*Room, 0, len(h.rooms))
	for _, rt := range h.rooms {
		out = append(out, rt)
	}
	return out
}

func cryptoPick(n int) int {
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		panic(err)
	}
	return int(v.Int64())
}
