package console

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// logged runs f with the default logger writing text to a buffer and returns
// what it wrote.
func logged(t *testing.T, f func()) string {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	})))
	t.Cleanup(func() { slog.SetDefault(old) })
	f()
	return buf.String()
}

func TestACameraStateChangeIsLogged(t *testing.T) {
	c := &console{subs: map[chan struct{}]struct{}{}}
	w := &watched{state: state{Name: "rx100m6", Connection: connecting}}
	yes := true
	got := logged(t, func() {
		c.set(w, state{Name: "rx100m6", Connection: connected, Recording: &yes, Picture: true})
		c.set(w, state{Name: "rx100m6", Connection: connected, Recording: &yes, Picture: true})
		c.set(w, state{Name: "rx100m6", Connection: disconnected, Error: "wlan1: lost"})
	})
	want := `level=INFO msg=camera camera=rx100m6 connection=connected recording=true picture=true
level=INFO msg=camera camera=rx100m6 connection=disconnected error="wlan1: lost"
`
	if got != want {
		t.Errorf("logged\n%s\nwant\n%s", got, want)
	}
}

func TestAWaitIsLogged(t *testing.T) {
	c := &console{subs: map[chan struct{}]struct{}{}}
	w := &watched{state: state{Name: "pixel9", Connection: disconnected}}
	got := logged(t, func() {
		c.set(w, state{Name: "pixel9", Connection: connecting, Waiting: "Blackmagic Camera"})
	})
	if want := `level=INFO msg=camera camera=pixel9 connection=connecting waiting="Blackmagic Camera"` + "\n"; got != want {
		t.Errorf("logged %q, want %q", got, want)
	}
}

func TestAServerStateChangeIsLogged(t *testing.T) {
	c := &console{subs: map[chan struct{}]struct{}{}, server: serverState{Connection: disconnected}}
	got := logged(t, func() {
		c.setServer(serverState{Connection: connected, Connecting: true})
		c.setServer(serverState{Connection: connected, Connecting: true})
		c.setServer(serverState{Connection: connected})
	})
	if n := strings.Count(got, "msg=server"); n != 2 {
		t.Errorf("logged %d server lines, want 2:\n%s", n, got)
	}
	if !strings.Contains(got, "msg=server connection=connected connecting=true\n") {
		t.Errorf("logged\n%s\nwant a line for the Connect", got)
	}
}
