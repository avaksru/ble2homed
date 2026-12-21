package esphome

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

// stateLog records the status of a source at every state notification.
type stateLog struct {
	mu   sync.Mutex
	list []types.SourceStatus
}

func (l *stateLog) add(s types.SourceStatus) {
	l.mu.Lock()
	l.list = append(l.list, s)
	l.mu.Unlock()
}

func (l *stateLog) get() []types.SourceStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]types.SourceStatus(nil), l.list...)
}

func TestSourceStatusFollowsConnection(t *testing.T) {
	p := newFakeProxy(t, &fakeProxy{name: "Hall Proxy"})
	p.afterSub = []func(*fakeConn){
		func(c *fakeConn) { _ = c.sendAdverts(adPublic); c.closeNow() },
		func(c *fakeConn) { _ = c.sendAdverts(adRandom) },
	}
	src, _ := newTestSource(t, p, types.ESPHomeSourceConfig{})
	var states stateLog
	src.OnStateChange(func() { states.add(src.Status()) })

	if st := src.Status(); st.Online || st.Type != types.SourceTypeESPHome || st.Since != 0 {
		t.Errorf("status before start: %+v", st)
	}
	mustStart(t, src, context.Background())
	collect(t, src.Advertisements(), 2)
	p.waitFor(t, "online again", func() bool {
		l := states.get()
		return len(l) >= 3 && l[len(l)-1].Online
	})

	l := states.get()
	if len(l) != 3 {
		t.Fatalf("%d state changes, want online, offline, online: %+v", len(l), l)
	}
	if on := l[0]; !on.Online || on.ID != "hall-proxy" || on.Version != "2026.12.0" ||
		on.FeatureFlags != 0x7F || on.Host != p.addr() || on.Encrypted || on.Since == 0 || on.LastError != "" {
		t.Errorf("online status: %+v", on)
	}
	if off := l[1]; off.Online || !strings.Contains(off.LastError, "EOF") {
		t.Errorf("offline status: %+v", off)
	}
	if on := l[2]; !on.Online || on.LastError != "" {
		t.Errorf("status after reconnecting: %+v", on)
	}
}

func TestSourceStatusUnreachableNotifiesOnce(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	_ = ln.Close() // nothing listens: every attempt is refused

	cfg := types.ESPHomeSourceConfig{
		Host: host, Port: atoi(port), Name: "garage", Keepalive: 30,
		PassiveScan: true, Key: "px7tsbK3C7bpXHr2OevEV2ZMg/FrNBw2+O2pNPbedtA=",
	}
	src, err := New(&cfg, zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	src.minBackoff, src.maxBackoff = 5*time.Millisecond, 5*time.Millisecond
	t.Cleanup(src.Stop)
	var states stateLog
	src.OnStateChange(func() { states.add(src.Status()) })
	mustStart(t, src, context.Background())

	time.Sleep(200 * time.Millisecond) // dozens of attempts
	l := states.get()
	if len(l) != 1 {
		t.Fatalf("%d notifications for repeated identical failures, want 1", len(l))
	}
	if st := l[0]; st.Online || st.ID != "garage" || st.ConfigName != "garage" ||
		!st.KeyConfigured || st.Keepalive != 30 || !st.PassiveScan || !st.Encrypted || st.Since == 0 ||
		!strings.Contains(st.LastError, "connect") {
		t.Errorf("status: %+v", st)
	}
}
