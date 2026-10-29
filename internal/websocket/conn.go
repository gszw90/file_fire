package websocket

import "sync"

const outQueueSize = 128

// Conn is one page. Encoded events queue in commit order for its single writer.
type Conn struct {
	ID     string
	UserID string

	out      chan []byte
	done     chan struct{}
	doneOnce sync.Once

	mu     sync.Mutex
	closed bool
	rooms  map[string]struct{}
}

func (c *Conn) Out() <-chan []byte    { return c.out }
func (c *Conn) Done() <-chan struct{} { return c.done }

func (c *Conn) closeDone() { c.doneOnce.Do(func() { close(c.done) }) }

func (c *Conn) subscribed(roomID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.rooms[roomID]
	return ok && !c.closed
}

// connMgr indexes connections by id (HTTP uploads quote it) and by user
// (user-wide events).
type connMgr struct {
	mu     sync.Mutex
	byID   map[string]*Conn
	byUser map[string]map[*Conn]struct{}
}

func newConnMgr() *connMgr {
	return &connMgr{byID: map[string]*Conn{}, byUser: map[string]map[*Conn]struct{}{}}
}

func (m *connMgr) add(conn *Conn) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.byID[conn.ID] = conn
	if m.byUser[conn.UserID] == nil {
		m.byUser[conn.UserID] = map[*Conn]struct{}{}
	}
	m.byUser[conn.UserID][conn] = struct{}{}
}

func (m *connMgr) remove(conn *Conn) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.byID, conn.ID)
	if cs := m.byUser[conn.UserID]; cs != nil {
		delete(cs, conn)
		if len(cs) == 0 {
			delete(m.byUser, conn.UserID)
		}
	}
}

func (m *connMgr) get(id string) *Conn {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byID[id]
}

// ofUser and all copy, so callers send without holding mu.
func (m *connMgr) ofUser(userID string) []*Conn {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Conn, 0, len(m.byUser[userID]))
	for c := range m.byUser[userID] {
		out = append(out, c)
	}
	return out
}

func (m *connMgr) all() []*Conn {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Conn, 0, len(m.byID))
	for _, c := range m.byID {
		out = append(out, c)
	}
	return out
}
