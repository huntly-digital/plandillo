package mcpserver

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// pingEvery matches the UI's event stream: well under the minute or two after which proxies drop a silent connection.
const pingEvery = 25 * time.Second

// keepAlive pings an open event stream (subscriptions/listen): the SDK writes nothing between its events.
func keepAlive(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := &pingWriter{ResponseWriter: w}
		defer p.close()
		next.ServeHTTP(p, r)
	})
}

// pingWriter adds an SSE comment, which clients ignore, between events. The SDK writes each event with one Write,
// so the lock keeps a ping from landing inside an event.
type pingWriter struct {
	http.ResponseWriter
	mu     sync.Mutex
	timer  *time.Timer // set by the first write of an event stream
	closed bool
}

func (p *pingWriter) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.timer == nil && !p.closed && strings.HasPrefix(p.Header().Get("Content-Type"), "text/event-stream") {
		p.timer = time.AfterFunc(pingEvery, p.ping)
	}
	return p.ResponseWriter.Write(b)
}

// FlushError is what http.ResponseController calls.
func (p *pingWriter) FlushError() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return http.NewResponseController(p.ResponseWriter).Flush()
}

func (p *pingWriter) ping() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	if _, err := io.WriteString(p.ResponseWriter, ": ping\n\n"); err != nil {
		return // the client is gone; the request context ends the stream
	}
	_ = http.NewResponseController(p.ResponseWriter).Flush()
	p.timer.Reset(pingEvery)
}

// close stops the pings: the response must not be written to after the handler returns.
func (p *pingWriter) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	if p.timer != nil {
		p.timer.Stop()
	}
}
