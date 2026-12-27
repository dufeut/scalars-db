// Package chaos holds fault-injection helpers for the stress tests: a TCP
// proxy that breaks a Postgres connection at a chosen point, and the switch
// that keeps tests of unfixed issues out of the normal run.
package chaos

import (
	"bytes"
	"net"
	neturl "net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Known marks a test as failing until the issue id (docs/resilience) is
// fixed: it is skipped unless STRESS_KNOWN=1. After the fix, delete the call.
func Known(t *testing.T, id string) {
	t.Helper()
	if os.Getenv("STRESS_KNOWN") != "1" {
		t.Skipf("known issue %s (STRESS_KNOWN=1 runs it)", id)
	}
}

// Soak reports whether the long mode is on (STRESS_SOAK=1).
func Soak() bool { return os.Getenv("STRESS_SOAK") == "1" }

// commitMsg is the simple-protocol query pgx sends for Tx.Commit.
var commitMsg = []byte("Q\x00\x00\x00\x0bcommit\x00")

// Proxy forwards connections to a Postgres server and can cut them around
// a COMMIT or freeze them.
type Proxy struct {
	ln     net.Listener
	target string

	commits  atomic.Int64
	cutAt    atomic.Int64 // cut at this commit (1-based); 0 for never
	delivery atomic.Bool  // true: the server gets the COMMIT, the client loses the answer
	cuts     atomic.Int64
	frozen   atomic.Bool

	mu    sync.Mutex
	conns []net.Conn
}

// NewProxy listens on localhost and forwards to host:port target.
func NewProxy(t *testing.T, target string) *Proxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &Proxy{ln: ln, target: target}
	go p.accept()
	t.Cleanup(p.Close)
	return p
}

// Host and port the proxy listens on.
func (p *Proxy) Addr() *net.TCPAddr { return p.ln.Addr().(*net.TCPAddr) }

// URL is url with its host and port replaced by the proxy's.
func (p *Proxy) URL(t *testing.T, url string) string {
	t.Helper()
	u, err := neturl.Parse(url)
	if err != nil {
		t.Fatal(err)
	}
	u.Host = p.Addr().String()
	return u.String()
}

// CutAtCommit cuts the connection at the n-th COMMIT from now: before the
// server sees it, or, when delivered, after the server ran it but before the
// client learns so (the ambiguous commit).
func (p *Proxy) CutAtCommit(n int, delivered bool) {
	p.commits.Store(0)
	p.delivery.Store(delivered)
	p.cutAt.Store(int64(n))
}

// Cuts is how many connections were cut at a COMMIT.
func (p *Proxy) Cuts() int { return int(p.cuts.Load()) }

// Commits is how many COMMITs passed since the last CutAtCommit.
func (p *Proxy) Commits() int { return int(p.commits.Load()) }

// Freeze stops (or resumes) forwarding in both directions: connections stay
// open but nothing answers, like a paused pooler or a black-holed route.
func (p *Proxy) Freeze(on bool) { p.frozen.Store(on) }

// Close stops the proxy and every connection through it.
func (p *Proxy) Close() {
	_ = p.ln.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.conns {
		_ = c.Close()
	}
}

func (p *Proxy) accept() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		s, err := net.Dial("tcp", p.target)
		if err != nil {
			_ = c.Close()
			continue
		}
		p.mu.Lock()
		p.conns = append(p.conns, c, s)
		p.mu.Unlock()
		drop := &atomic.Bool{}
		go p.pump(c, s, true, drop)
		go p.pump(s, c, false, drop)
	}
}

func (p *Proxy) pump(from, to net.Conn, client bool, drop *atomic.Bool) {
	defer from.Close()
	defer to.Close()
	buf := make([]byte, 64<<10)
	for {
		n, err := from.Read(buf)
		if n > 0 {
			for p.frozen.Load() {
				time.Sleep(5 * time.Millisecond)
			}
			if !client && drop.Load() {
				return // the COMMIT ran; its answer is lost
			}
			if client && bytes.Contains(buf[:n], commitMsg) && p.commits.Add(1) == p.cutAt.Load() {
				p.cuts.Add(1)
				if !p.delivery.Load() {
					return
				}
				drop.Store(true)
			}
			if _, werr := to.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
