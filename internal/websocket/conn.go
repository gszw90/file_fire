package websocket

import (
	"sync"
	"time"
)

const (
	outQueueSize         = 128
	pendingRetryInterval = 100 * time.Millisecond
)

type pendingMessage struct {
	data []byte
	next *pendingMessage
}

// Conn is one page. Encoded events queue in commit order for its single writer.
type Conn struct {
	ID     string
	UserID string

	out         chan []byte
	queueMu     sync.Mutex
	pendingHead *pendingMessage
	pendingTail *pendingMessage
	done        chan struct{}
	doneOnce    sync.Once

	mu     sync.Mutex
	closed bool
	rooms  map[string]struct{}
}

func (conn *Conn) Out() <-chan []byte    { return conn.out }
func (conn *Conn) Done() <-chan struct{} { return conn.done }

func (conn *Conn) closeDone() { conn.doneOnce.Do(func() { close(conn.done) }) }

// enqueue 保持顺序，不等待网络发送。
func (conn *Conn) enqueue(msg []byte) {
	conn.queueMu.Lock()
	defer conn.queueMu.Unlock()
	select {
	case <-conn.done:
		return
	default:
	}
	if conn.pendingHead == nil {
		select {
		case conn.out <- msg:
			return
		default:
		}
	}
	node := &pendingMessage{data: msg}
	if conn.pendingTail == nil {
		conn.pendingHead = node
	} else {
		conn.pendingTail.next = node
	}
	conn.pendingTail = node
}

// forward 定时重试积压，关闭时释放链表。
func (conn *Conn) forward() {
	ticker := time.NewTicker(pendingRetryInterval)
	defer ticker.Stop()
	defer func() {
		conn.queueMu.Lock()
		conn.pendingHead, conn.pendingTail = nil, nil
		conn.queueMu.Unlock()
	}()
	for {
		select {
		case <-conn.done:
			return
		case <-ticker.C:
			conn.flushPending()
		}
	}
}

// flushPending 发送成功才移除队首。
func (conn *Conn) flushPending() {
	conn.queueMu.Lock()
	defer conn.queueMu.Unlock()
	for conn.pendingHead != nil {
		select {
		case <-conn.done:
			return
		default:
		}
		select {
		case conn.out <- conn.pendingHead.data:
			conn.pendingHead = conn.pendingHead.next
			if conn.pendingHead == nil {
				conn.pendingTail = nil
			}
		default:
			return
		}
	}
}

func (conn *Conn) subscribed(roomID string) bool {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	_, ok := conn.rooms[roomID]
	return ok && !conn.closed
}

// connMgr indexes connections by id (HTTP uploads quote it) and by user
// (user-wide events).
type connMgr struct {
	mu     sync.Mutex
	byID   map[string]*Conn              // id -> connection
	byUser map[string]map[*Conn]struct{} // user -> connections
}

func newConnMgr() *connMgr {
	return &connMgr{byID: map[string]*Conn{}, byUser: map[string]map[*Conn]struct{}{}}
}

func (mgr *connMgr) add(conn *Conn) {
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	mgr.byID[conn.ID] = conn
	if mgr.byUser[conn.UserID] == nil {
		mgr.byUser[conn.UserID] = map[*Conn]struct{}{}
	}
	mgr.byUser[conn.UserID][conn] = struct{}{}
}

func (mgr *connMgr) remove(conn *Conn) {
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	delete(mgr.byID, conn.ID)
	if conns := mgr.byUser[conn.UserID]; conns != nil {
		delete(conns, conn)
		if len(conns) == 0 {
			delete(mgr.byUser, conn.UserID)
		}
	}
}

func (mgr *connMgr) get(id string) *Conn {
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	return mgr.byID[id]
}

// ofUser and all copy, so callers send without holding mu.
func (mgr *connMgr) ofUser(userID string) []*Conn {
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	out := make([]*Conn, 0, len(mgr.byUser[userID]))
	for c := range mgr.byUser[userID] {
		out = append(out, c)
	}
	return out
}

func (mgr *connMgr) all() []*Conn {
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	out := make([]*Conn, 0, len(mgr.byID))
	for _, c := range mgr.byID {
		out = append(out, c)
	}
	return out
}
