package handler

import (
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"time"
)

// streamIdle is the per-read/write idle deadline for file streams; there is
// no short total transfer timeout.
const streamIdle = 60 * time.Second

var errStopped = errors.New("transfer cancelled")

// idleReader resets the read deadline before every Read; stop makes the
// pending and all later reads fail at once.
type idleReader struct {
	r       io.Reader
	rc      *http.ResponseController
	stopped atomic.Bool
}

func (b *idleReader) Read(p []byte) (int, error) {
	if b.stopped.Load() {
		return 0, errStopped
	}
	b.rc.SetReadDeadline(time.Now().Add(streamIdle))
	return b.r.Read(p)
}

func (b *idleReader) stop() {
	b.stopped.Store(true)
	b.rc.SetReadDeadline(time.Now())
}

// idleWriter resets the write deadline before every Write so a stalled
// client cannot pin a download forever; stop aborts it.
type idleWriter struct {
	http.ResponseWriter
	rc      *http.ResponseController
	stopped atomic.Bool
}

func (w *idleWriter) Write(p []byte) (int, error) {
	if w.stopped.Load() {
		return 0, errStopped
	}
	w.rc.SetWriteDeadline(time.Now().Add(streamIdle))
	return w.ResponseWriter.Write(p)
}

func (w *idleWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *idleWriter) stop() {
	w.stopped.Store(true)
	w.rc.SetWriteDeadline(time.Now())
}
