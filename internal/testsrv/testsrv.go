// Package testsrv runs the real router, WebSocket handler, SQLite store and
// data directory for integration tests, with a controllable clock and random
// choice. It is test support only; production code never imports it.
package testsrv

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"file_fire/internal/app"
	"file_fire/internal/config"
	"file_fire/internal/dto"
	apperr "file_fire/internal/errors"
	"file_fire/internal/gen"
	"file_fire/internal/service"
	"file_fire/internal/websocket"

	ws "github.com/coder/websocket"
)

// Clock is a manually advanced clock.
type Clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *Clock) Advance(duration time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(duration)
	c.mu.Unlock()
}

// Env is one running server.
type Env struct {
	T     testing.TB
	App   *app.App
	Hub   *websocket.Hub
	Svc   *service.Services
	Cfg   config.Config
	URL   string
	Clock *Clock
	Pick  atomic.Value // func(n int) (int, error)
	// AfterRename, when set before Start/Restart, pauses uploads between file
	// rename and database commit.
	AfterRename func()
	srv         *httptest.Server
	close       func()       // stops the App and releases hub, database and data directory
	h           atomic.Value // http.Handler
}

// Start launches a server; mod may adjust the config (DataDir and PublicURL
// are preset). Everything is closed with the test.
func Start(t testing.TB, mod func(*config.Config)) *Env {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	e := &Env{T: t, Clock: &Clock{t: time.Date(2026, 10, 19, 8, 0, 0, 0, time.UTC)}}
	e.Pick.Store(func(n int) (int, error) { return 0, nil })
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler, valid := e.h.Load().(http.Handler)
		if !valid {
			http.Error(w, "service is not ready", http.StatusServiceUnavailable)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	e.URL = e.srv.URL
	e.Cfg = config.Default(t.TempDir())
	e.Cfg.PublicURL = e.URL
	if mod != nil {
		mod(&e.Cfg)
	}
	e.open()
	t.Cleanup(func() {
		e.close()
		e.srv.CloseClientConnections()
		e.srv.Close()
	})
	return e
}

func (e *Env) open() {
	if err := e.TryOpen(); err != nil {
		e.T.Fatalf("service.New: %v", err)
	}
}

// TryOpen starts the service on the current data directory, returning the
// startup (recovery) error instead of failing the test.
func (e *Env) TryOpen() error {
	a, cleanup, err := gen.NewApp(e.Cfg, websocket.Options{
		Now: e.Clock.Now,
		Pick: func(n int) (int, error) {
			pick, valid := e.Pick.Load().(func(int) (int, error))
			if !valid || pick == nil {
				return 0, fmt.Errorf("election picker is not configured")
			}
			return pick(n)
		},
		NoTimers: true,
		Logger:   slog.New(slog.NewTextHandler(testLog{e.T}, &slog.HandlerOptions{Level: slog.LevelError})),
		AfterPublishRename: func() {
			if e.AfterRename != nil {
				e.AfterRename()
			}
		},
	}, nil)
	if err != nil {
		return err
	}
	a.Start()
	e.App, e.Hub, e.Svc, e.close = a, a.Hub, a.Services, cleanup
	e.h.Store(a.Handler)
	return nil
}

// Stop closes the service (simulating the process being down); call
// TryOpen or open via Restart afterwards.
func (e *Env) Stop() {
	e.close()
	e.srv.CloseClientConnections()
}

// Restart closes the service (all connections drop) and reopens the same
// data directory, running startup recovery. mod may change the config.
func (e *Env) Restart(mod func(*config.Config)) {
	e.close()
	e.srv.CloseClientConnections()
	if mod != nil {
		mod(&e.Cfg)
	}
	e.open()
}

// Client is one browser identity (cookie jar).
type Client struct {
	e      *Env
	HTTP   *http.Client
	UserID string
	Nick   string
}

func (e *Env) NewClient() *Client {
	jar, _ := cookiejar.New(nil)
	c := &Client{e: e, HTTP: &http.Client{Jar: jar}}
	var u dto.User
	if st := c.Do("POST", "/api/identity", nil, &u); st != 0 {
		e.T.Fatalf("identity status %d", st)
	}
	c.UserID, c.Nick = u.UserID, u.Nickname
	return c
}

// Do sends a request with the public Origin and decodes the response data
// into out. It returns the response code (0 = success).
func (c *Client) Do(method, path string, body any, out any) int {
	var r io.Reader
	if b, ok := body.(io.Reader); ok {
		r = b
	} else if body != nil {
		r = jsonBody(body)
	}
	resp := c.Raw(method, path, r, nil)
	defer resp.Body.Close()
	code, _ := Decode(resp, out)
	return code
}

func (c *Client) Raw(method, path string, body io.Reader, hdr http.Header) *http.Response {
	req, _ := http.NewRequest(method, c.e.URL+path, body)
	req.Header.Set("Origin", c.e.URL)
	for k, v := range hdr {
		req.Header[k] = v
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		c.e.T.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

// Decode reads an API response {code, message, data}: data goes into out on
// success. It returns the code (0 = success) and, for other codes, the error.
// Non-JSON bodies (file downloads) map 2xx to 0 and anything else to the
// HTTP status.
func Decode(resp *http.Response, out any) (int, *apperr.APIError) {
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		if resp.StatusCode/100 == 2 {
			return 0, nil
		}
		return resp.StatusCode, &apperr.APIError{Status: apperr.Status{Message: resp.Status}}
	}
	var body struct {
		apperr.Status
		Data json.RawMessage `json:"data"`
	}
	json.NewDecoder(resp.Body).Decode(&body)
	if body.Code != apperr.ApiErrCodeOK {
		var d dto.ErrorData
		json.Unmarshal(body.Data, &d)
		return int(body.Code), &apperr.APIError{Status: body.Status, Retryable: d.Retryable, RetryAt: d.RetryAt}
	}
	if out != nil {
		json.Unmarshal(body.Data, out)
	}
	return 0, nil
}

// Page is one WebSocket page connection collecting all received envelopes.
type Page struct {
	c      *Client
	conn   *ws.Conn
	ConnID string
	mu     sync.Mutex
	cond   *sync.Cond
	events []dto.Envelope
	at     []time.Time // receive time of each event (monotonic)
	closed bool
	seq    int
}

func (c *Client) Dial() *Page {
	u, _ := url.Parse(c.e.URL)
	hdr := http.Header{"Origin": {c.e.URL}}
	for _, ck := range c.HTTP.Jar.Cookies(u) {
		hdr.Add("Cookie", ck.Name+"="+ck.Value)
	}
	conn, _, err := ws.Dial(context.Background(), "ws"+strings.TrimPrefix(c.e.URL, "http")+"/ws", &ws.DialOptions{HTTPHeader: hdr})
	if err != nil {
		c.e.T.Fatalf("dial: %v", err)
	}
	conn.SetReadLimit(1 << 24)
	p := &Page{c: c, conn: conn}
	p.cond = sync.NewCond(&p.mu)
	go func() {
		for {
			_, data, err := conn.Read(context.Background())
			p.mu.Lock()
			if err != nil {
				p.closed = true
				p.cond.Broadcast()
				p.mu.Unlock()
				return
			}
			var env dto.Envelope
			json.Unmarshal(data, &env)
			p.events = append(p.events, env)
			p.at = append(p.at, time.Now())
			p.cond.Broadcast()
			p.mu.Unlock()
		}
	}()
	ready := p.Wait("connection.ready", "")
	var r struct {
		ConnectionID string `json:"connection_id"`
	}
	json.Unmarshal(ready.Payload, &r)
	p.ConnID = r.ConnectionID
	c.e.T.Cleanup(p.Close)
	return p
}

func (p *Page) Close() { p.conn.CloseNow() }

// Closed reports whether the server closed the connection.
func (p *Page) Closed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

// waitFor blocks until pred matches an event at index ≥ from or 5 s pass.
func (p *Page) waitFor(pred func(dto.Envelope) bool, from int) (dto.Envelope, int, bool) {
	deadline := time.Now().Add(5 * time.Second)
	timer := time.AfterFunc(5*time.Second, func() { p.mu.Lock(); p.cond.Broadcast(); p.mu.Unlock() })
	defer timer.Stop()
	p.mu.Lock()
	defer p.mu.Unlock()
	for {
		for i := from; i < len(p.events); i++ {
			if pred(p.events[i]) {
				return p.events[i], i, true
			}
		}
		if p.closed || time.Now().After(deadline) {
			return dto.Envelope{}, 0, false
		}
		p.cond.Wait()
	}
}

// Wait returns the first event of type typ (and room, if non-empty) received
// so far or later.
func (p *Page) Wait(typ, room string) dto.Envelope {
	ev, _, ok := p.waitFor(func(e dto.Envelope) bool { return e.Type == typ && (room == "" || e.RoomID == room) }, 0)
	if !ok {
		p.c.e.T.Fatalf("timeout waiting for %s room=%s; got %v", typ, room, p.Types())
	}
	return ev
}

// Mark returns the current event count; WaitAfter only looks at newer events.
func (p *Page) Mark() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.events)
}

func (p *Page) WaitAfter(mark int, typ, room string) dto.Envelope {
	ev, _, ok := p.waitFor(func(e dto.Envelope) bool { return e.Type == typ && (room == "" || e.RoomID == room) }, mark)
	if !ok {
		p.c.e.T.Fatalf("timeout waiting for %s after %d; got %v", typ, mark, p.Types())
	}
	return ev
}

// Events returns a copy of all received events.
func (p *Page) Events() []dto.Envelope {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]dto.Envelope(nil), p.events...)
}

func (p *Page) Types() []string {
	var out []string
	for _, e := range p.Events() {
		out = append(out, e.Type)
	}
	return out
}

// Cmd sends a command and waits for its ack or error. It returns the ack
// payload, or the APIError.
func (p *Page) Cmd(typ, room string, payload any) (json.RawMessage, *apperr.APIError) {
	p.mu.Lock()
	p.seq++
	id := fmt.Sprintf("r%d", p.seq)
	p.mu.Unlock()
	b, _ := json.Marshal(payload)
	env, _ := json.Marshal(dto.Envelope{V: 1, Type: typ, RequestID: id, RoomID: room, Payload: b})
	if err := p.conn.Write(context.Background(), ws.MessageText, env); err != nil {
		p.c.e.T.Fatalf("write: %v", err)
	}
	ev, _, ok := p.waitFor(func(e dto.Envelope) bool {
		return e.RequestID == id && (e.Type == "command.ack" || e.Type == "command.error")
	}, 0)
	if !ok {
		p.c.e.T.Fatalf("no reply to %s", typ)
	}
	if ev.Type == "command.error" {
		var e apperr.APIError
		json.Unmarshal(ev.Payload, &e)
		return nil, &e
	}
	return ev.Payload, nil
}

// MustCmd fails the test on command.error.
func (p *Page) MustCmd(typ, room string, payload any) json.RawMessage {
	r, err := p.Cmd(typ, room, payload)
	if err != nil {
		p.c.e.T.Fatalf("%s: %v", typ, err)
	}
	return r
}

// Snapshot returns the latest room.snapshot received for room.
func (p *Page) Snapshot(room string) dto.RoomSnapshot {
	p.Wait("room.snapshot", room)
	var snap dto.RoomSnapshot
	found := false
	for _, e := range p.Events() {
		if e.Type == "room.snapshot" && e.RoomID == room {
			json.Unmarshal(e.Payload, &snap)
			found = true
		}
	}
	if !found {
		p.c.e.T.Fatalf("no snapshot for %s", room)
	}
	return snap
}

// CreateRoom creates a room from page p and returns room id and a fresh invite URL.
func (p *Page) CreateRoom() (string, string) {
	var r struct {
		RoomID string `json:"room_id"`
	}
	json.Unmarshal(p.MustCmd("room.create", "", map[string]any{}), &r)
	return r.RoomID, p.c.Invite(r.RoomID)
}

// Secret extracts the invite secret from an invite URL fragment.
func Secret(inviteURL string) string {
	_, s, _ := strings.Cut(inviteURL, "#invite=")
	return s
}

// Join redeems an invite from page p; vary device to get distinct device hashes.
func (p *Page) Join(room, inviteURL, device string) *apperr.APIError {
	_, err := p.Cmd("room.join", room, map[string]any{"invite_secret": Secret(inviteURL), "device_id": device})
	return err
}

// MustJoin is Join for setup steps; a failed join would surface later as an
// unrelated assertion.
func (p *Page) MustJoin(room, inviteURL, device string) {
	if err := p.Join(room, inviteURL, device); err != nil {
		p.c.e.T.Fatalf("join: %v", err)
	}
}

// Invite creates a new one-time invite over HTTP.
func (c *Client) Invite(room string) string {
	var r struct {
		URL string `json:"url"`
	}
	if st := c.Do("POST", "/api/room/"+room+"/invite", map[string]any{}, &r); st != 0 {
		c.e.T.Fatalf("invite status %d", st)
	}
	return r.URL
}

// Send posts a text message and returns the created message.
func (p *Page) Send(room, cmid, text string) (dto.ChatMessage, *apperr.APIError) {
	r, err := p.Cmd("message.send", room, map[string]any{"client_message_id": cmid, "submission_id": "s-" + cmid, "text": text})
	if err != nil {
		return dto.ChatMessage{}, err
	}
	var v struct {
		Message dto.ChatMessage `json:"message"`
	}
	json.Unmarshal(r, &v)
	return v.Message, nil
}

// Eventually polls cond for up to 5 s.
func Eventually(t testing.TB, cond func() bool, msg string) {
	t.Helper()
	for range 500 {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("condition not met: %s", msg)
}

// DB opens a separate connection to the live SQLite file for assertions.
func (e *Env) DB() *sql.DB {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(e.Cfg.DataDir, "store.sqlite")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		e.T.Fatal(err)
	}
	e.T.Cleanup(func() { db.Close() })
	return db
}

// Count runs a COUNT-style query and returns the integer.
func (e *Env) Count(query string, args ...any) int {
	var n int
	if err := e.DB().QueryRow(query, args...).Scan(&n); err != nil {
		e.T.Fatalf("count %q: %v", query, err)
	}
	return n
}

// CreateBatch posts an upload batch; it returns the batch, response code and error.
func (c *Client) CreateBatch(room, connID, submission string, items ...dto.BatchItemRequest) (dto.UploadBatch, int, *apperr.APIError) {
	var b dto.UploadBatch
	resp := c.Raw("POST", "/api/room/"+room+"/upload", jsonBody(dto.BatchRequest{SubmissionID: submission, ConnectionID: connID, Items: items}), nil)
	defer resp.Body.Close()
	code, err := Decode(resp, &b)
	return b, code, err
}

// PutItem streams body as one item; contentLength < 0 sends it chunked.
func (c *Client) PutItem(room, batch, upload string, body io.Reader, contentLength int64) (dto.UploadItem, int, *apperr.APIError) {
	req, _ := http.NewRequest("PUT", c.e.URL+"/api/room/"+room+"/upload/"+batch+"/items/"+upload, body)
	req.Header.Set("Origin", c.e.URL)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.ContentLength = contentLength
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return dto.UploadItem{}, 0, &apperr.APIError{Status: apperr.Status{Message: err.Error()}} // network failure: no code
	}
	defer resp.Body.Close()
	var it dto.UploadItem
	code, apiErr := Decode(resp, &it)
	return it, code, apiErr
}

func jsonBody(value any) io.Reader {
	j, _ := json.Marshal(value)
	return strings.NewReader(string(j))
}

// Upload sends one file as a one-item batch and completes it.
func (p *Page) Upload(room, cmid, name string, data []byte) dto.UploadItem {
	b, st, err := p.c.CreateBatch(room, p.ConnID, "sub-"+cmid, dto.BatchItemRequest{ClientMessageID: cmid, Name: name, SizeBytes: int64(len(data))})
	if err != nil {
		p.c.e.T.Fatalf("create batch %d: %v", st, err)
	}
	it := b.Items[0]
	if it.Status != dto.ItemSucceeded {
		var perr *apperr.APIError
		it, st, perr = p.c.PutItem(room, b.BatchID, it.UploadID, bytes.NewReader(data), int64(len(data)))
		if perr != nil {
			p.c.e.T.Fatalf("put %d: %v", st, perr)
		}
	}
	p.c.Do("POST", "/api/room/"+room+"/upload/"+b.BatchID+"/complete", map[string]any{}, nil)
	return it
}

type testLog struct{ t testing.TB }

func (l testLog) Write(p []byte) (int, error) {
	l.t.Log(strings.TrimSpace(string(p)))
	return len(p), nil
}

// TimedEvents returns all events with their receive times.
func (p *Page) TimedEvents() ([]dto.Envelope, []time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]dto.Envelope(nil), p.events...), append([]time.Time(nil), p.at...)
}

// EmptySince returns the room's stored empty_since, or "" when NULL.
func (e *Env) EmptySince(room string) string {
	var v *string
	e.DB().QueryRow(`SELECT empty_since FROM rooms WHERE id = ?`, room).Scan(&v)
	if v == nil {
		return ""
	}
	return *v
}
