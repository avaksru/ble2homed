package proxydiscovery

import (
	"context"
	"errors"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/avaksru/ble2homed/internal/esphome"
	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

// fakeBrowser returns the entries set by the test.
type fakeBrowser struct {
	mu      sync.Mutex
	entries []Entry
	err     error
	calls   int
}

func (b *fakeBrowser) set(e ...Entry) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.entries, b.err = e, nil
}

func (b *fakeBrowser) Browse(context.Context) ([]Entry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	return append([]Entry(nil), b.entries...), b.err
}

func (b *fakeBrowser) browseCalls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

// fakeProxy records how it was created; the test sets its state.
type fakeProxy struct {
	cfg     types.ESPHomeSourceConfig
	failure error
	online  bool
	gaveUp  bool
	stopped bool
}

func (p *fakeProxy) ID() string                                 { return esphome.SourceID(p.cfg.Name) }
func (p *fakeProxy) SourceConfig() types.ESPHomeSourceConfig    { return p.cfg }
func (p *fakeProxy) Start(context.Context) error                { return nil }
func (p *fakeProxy) Stop()                                      { p.stopped = true }
func (p *fakeProxy) Advertisements() <-chan types.Advertisement { return nil }
func (p *fakeProxy) Online() bool                               { return p.online }
func (p *fakeProxy) GaveUp() bool                               { return p.gaveUp || p.failure != nil }

type fakeStatic struct{ id, host, mac string }

func (s fakeStatic) ID() string        { return s.id }
func (s fakeStatic) Host() string      { return s.host }
func (s fakeStatic) DeviceMAC() string { return s.mac }

type harness struct {
	m       *Manager
	b       *fakeBrowser
	now     time.Time
	active  map[string]*fakeProxy // by ID
	added   []string
	removed []string
}

func newHarness(t *testing.T, cfg types.DiscoveryConfig, static ...Static) *harness {
	t.Helper()
	cfg.MDNS = true
	if err := cfg.Normalize(); err != nil {
		t.Fatal(err)
	}
	h := &harness{b: &fakeBrowser{}, now: time.Unix(1_700_000_000, 0), active: map[string]*fakeProxy{}}
	h.m = New(Options{
		Config:  cfg,
		Browser: h.b,
		Static:  static,
		Factory: func(c types.ESPHomeSourceConfig, failure error) (Proxy, error) {
			return &fakeProxy{cfg: c, failure: failure}, nil
		},
		Add: func(p Proxy) {
			if h.active[p.ID()] != nil {
				t.Errorf("source %s added twice", p.ID())
			}
			h.active[p.ID()] = p.(*fakeProxy)
			h.added = append(h.added, p.ID())
		},
		Remove: func(p Proxy) {
			if h.active[p.ID()] != p {
				t.Errorf("removing unknown source %s", p.ID())
			}
			delete(h.active, p.ID())
			p.Stop()
			h.removed = append(h.removed, p.ID())
		},
		Logger: zerolog.Nop(),
		Now:    func() time.Time { return h.now },
	})
	return h
}

func (h *harness) step(t *testing.T, e ...Entry) {
	t.Helper()
	h.b.set(e...)
	if err := h.m.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) ids() string {
	var ids []string
	for id := range h.active {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return strings.Join(ids, ",")
}

func entry(name, ip string, txt ...string) Entry {
	return Entry{Name: name + "._esphomelib._tcp.local.", Host: strings.ToUpper(name) + ".local.",
		IPv4: net.ParseIP(ip), Port: 6053, TXT: txt}
}

func TestManagerAddsDiscoveredDevices(t *testing.T) {
	h := newHarness(t, types.DiscoveryConfig{PassiveScan: true, Keepalive: 30})
	h.step(t, entry("xzg-210f", "10.0.0.88", "mac=08d1f92d210f"), entry("xzg-4f17", "10.0.0.82"))
	if h.ids() != "xzg-210f,xzg-4f17" {
		t.Fatalf("sources = %s", h.ids())
	}

	p := h.active["xzg-210f"]
	want := types.ESPHomeSourceConfig{Host: "10.0.0.88", Port: 6053, Name: "xzg-210f", Keepalive: 30, PassiveScan: true}
	if p.cfg != want || p.failure != nil {
		t.Errorf("source config = %+v, failure %v", p.cfg, p.failure)
	}
	// The next answers change nothing.
	h.step(t, entry("xzg-210f", "10.0.0.88", "mac=08d1f92d210f"), entry("xzg-4f17", "10.0.0.82"))
	if len(h.added) != 2 || len(h.removed) != 0 {
		t.Errorf("added %v, removed %v", h.added, h.removed)
	}
}

func TestManagerRemovedSourceDoesNotReturn(t *testing.T) {
	h := newHarness(t, types.DiscoveryConfig{})
	h.step(t, entry("proxy-a", "10.0.0.1", "mac=aabbcc000001"))
	if !h.m.RemoveSource("proxy-a") {
		t.Fatal("RemoveSource returned false")
	}
	h.step(t, entry("proxy-a", "10.0.0.1", "mac=aabbcc000001"))
	h.step(t, entry("proxy-a", "10.0.0.2", "mac=aabbcc000001"))
	if h.ids() != "" || len(h.added) != 1 {
		t.Fatalf("removed source returned: active=%s, added=%v", h.ids(), h.added)
	}
}

func TestManagerBrowsesOnlyWhenEnabled(t *testing.T) {
	browser := &fakeBrowser{}
	var enabled atomic.Bool
	manager := New(Options{
		Config:  types.DiscoveryConfig{MDNS: true, Interval: 10},
		Browser: browser,
		Enabled: enabled.Load,
		Factory: func(c types.ESPHomeSourceConfig, failure error) (Proxy, error) {
			return &fakeProxy{cfg: c, failure: failure}, nil
		},
		Add:    func(Proxy) {},
		Remove: func(Proxy) {},
		Logger: zerolog.Nop(),
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		manager.Run(ctx)
		close(done)
	}()
	time.Sleep(100 * time.Millisecond)
	if calls := browser.browseCalls(); calls != 0 {
		cancel()
		<-done
		t.Fatalf("mDNS Browse called %d times while Permit Join was disabled", calls)
	}

	enabled.Store(true)
	deadline := time.After(1500 * time.Millisecond)
	for browser.browseCalls() == 0 {
		select {
		case <-deadline:
			cancel()
			<-done
			t.Fatal("mDNS Browse was not called after Permit Join was enabled")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	<-done
}

// A device that stops answering keeps its source until it has been offline
// and silent for forget_after.
func TestManagerForgetsLongGoneDevices(t *testing.T) {
	h := newHarness(t, types.DiscoveryConfig{ForgetAfter: 600})
	h.step(t, entry("a", "10.0.0.1"), entry("b", "10.0.0.2"))
	h.active["a"].online = true
	h.now = h.now.Add(10 * time.Minute)
	h.step(t) // nobody answers
	if h.ids() != "a,b" {
		t.Fatalf("removed too early: %s", h.ids())
	}
	h.now = h.now.Add(time.Second)
	h.step(t)
	// b is gone; a is still connected, so mDNS silence alone does not count.
	if h.ids() != "a" {
		t.Fatalf("sources = %s", h.ids())
	}
	h.active["a"].online = false
	h.step(t)
	if h.ids() != "" {
		t.Fatalf("sources = %s", h.ids())
	}
	// A device that comes back gets a source again.
	h.step(t, entry("b", "10.0.0.2"))
	if h.ids() != "b" {
		t.Fatalf("sources = %s", h.ids())
	}
}

func TestManagerKeepsSourcesWithForgetDisabled(t *testing.T) {
	h := newHarness(t, types.DiscoveryConfig{ForgetAfter: -1})
	h.step(t, entry("a", "10.0.0.1"))
	h.now = h.now.Add(1000 * time.Hour)
	h.step(t)
	if h.ids() != "a" {
		t.Fatalf("sources = %s", h.ids())
	}
}

// A device on a new address gets a new source there once the old one is
// offline; a connected source is not disturbed.
func TestManagerFollowsAddressChange(t *testing.T) {
	h := newHarness(t, types.DiscoveryConfig{})
	h.step(t, entry("a", "10.0.0.1", "mac=aabbccddeeff"))
	old := h.active["a"]
	old.online = true
	h.step(t, entry("a", "10.0.0.9", "mac=aabbccddeeff"))
	if h.active["a"] != old {
		t.Fatal("connected source replaced")
	}
	old.online = false
	h.step(t, entry("a", "10.0.0.9", "mac=aabbccddeeff"))
	p := h.active["a"]
	if p == old || !old.stopped || p.cfg.Host != "10.0.0.9" {
		t.Fatalf("source not moved: %+v (old stopped %v)", p.cfg, old.stopped)
	}
	if len(h.added) != 2 || len(h.removed) != 1 {
		t.Errorf("added %v, removed %v", h.added, h.removed)
	}
}

func TestManagerSkipsStaticSources(t *testing.T) {
	h := newHarness(t, types.DiscoveryConfig{},
		fakeStatic{id: "by-ip", host: "10.0.0.1"},
		fakeStatic{id: "by-name", host: "XZG-B.local"},
		fakeStatic{id: "c", host: "proxy-c.lan"},                               // same source ID
		fakeStatic{id: "by-mac", host: "192.0.2.50", mac: "AA:BB:CC:00:00:04"}, // same device MAC
	)
	h.step(t,
		entry("xzg-a", "10.0.0.1"),
		entry("xzg-b", "10.0.0.2"),
		entry("c", "10.0.0.3"),
		entry("d", "10.0.0.4", "mac=aabbcc000004"),
		entry("e", "10.0.0.5"),
	)
	if h.ids() != "e" {
		t.Fatalf("sources = %s", h.ids())
	}
}

// A static source learns its device's MAC only once connected: a
// discovered duplicate added before that is removed then.
func TestManagerDropsDuplicateFoundLater(t *testing.T) {
	st := &mutableStatic{fakeStatic{id: "garage", host: "garage.lan"}}
	h := newHarness(t, types.DiscoveryConfig{}, st)
	h.step(t, entry("xzg-9", "10.0.0.9", "mac=aabbcc000009"))
	if h.ids() != "xzg-9" {
		t.Fatalf("sources = %s", h.ids())
	}
	st.mac = "aa:bb:cc:00:00:09"
	h.step(t, entry("xzg-9", "10.0.0.9", "mac=aabbcc000009"))
	if h.ids() != "" || len(h.removed) != 1 {
		t.Fatalf("sources = %s, removed %v", h.ids(), h.removed)
	}
}

type mutableStatic struct{ fakeStatic }

func (s *mutableStatic) DeviceMAC() string { return s.mac }

func TestManagerIncludeExclude(t *testing.T) {
	h := newHarness(t, types.DiscoveryConfig{Include: []string{"XZG-*", "garage"}, Exclude: []string{"xzg-test*"}})
	h.step(t, entry("xzg-1", "10.0.0.1"), entry("xzg-test2", "10.0.0.2"), entry("garage", "10.0.0.3"),
		entry("kitchen-light", "10.0.0.4"))
	if h.ids() != "garage,xzg-1" {
		t.Fatalf("sources = %s", h.ids())
	}
}

const (
	keyA = "dGVzdGtleXRlc3RrZXl0ZXN0a2V5dGVzdGtleTEyMzQ=" // 32 bytes
	keyB = "b3RoZXJrZXlvdGhlcmtleW90aGVya2V5b3RoZXIxMjM="
)

func TestManagerKeys(t *testing.T) {
	h := newHarness(t, types.DiscoveryConfig{Keys: map[string]string{
		"Proxy-A":           keyA, // by name, any case
		"AA:BB:CC:00:00:02": keyB, // by MAC
		"Garage Proxy":      keyA, // by friendly name
	}})
	h.step(t,
		entry("proxy-a", "10.0.0.1", "api_encryption=Noise_NNpsk0_25519_ChaChaPoly_SHA256"),
		entry("proxy-b", "10.0.0.2", "mac=aabbcc000002", "api_encryption=Noise_NNpsk0_25519_ChaChaPoly_SHA256"),
		entry("proxy-c", "10.0.0.3", "friendly_name=Garage Proxy"),
		entry("proxy-d", "10.0.0.4", "api_encryption=Noise_NNpsk0_25519_ChaChaPoly_SHA256"),
		entry("proxy-e", "10.0.0.5"),
	)
	for id, want := range map[string]string{"proxy-a": keyA, "proxy-b": keyB, "proxy-c": keyA, "proxy-d": "", "proxy-e": ""} {
		p := h.active[id]
		if p == nil || p.cfg.Key != want {
			t.Errorf("%s: %+v", id, p)
		}
	}
	// Encrypted and no key: a source that reports the missing key, nothing else.
	if p := h.active["proxy-d"]; !errors.Is(p.failure, esphome.ErrNoKey) {
		t.Errorf("proxy-d failure = %v", p.failure)
	}
	for _, id := range []string{"proxy-a", "proxy-b", "proxy-c", "proxy-e"} {
		if h.active[id].failure != nil {
			t.Errorf("%s failure = %v", id, h.active[id].failure)
		}
	}
}

// A device that is not a proxy keeps its (given-up) source and is not tried
// again, unless its firmware changes.
func TestManagerNonProxy(t *testing.T) {
	h := newHarness(t, types.DiscoveryConfig{})
	h.step(t, entry("kitchen-light", "10.0.0.4", "version=2025.1.0"))
	first := h.active["kitchen-light"]
	first.gaveUp = true
	for i := 0; i < 5; i++ {
		h.step(t, entry("kitchen-light", "10.0.0.4", "version=2025.1.0"))
	}
	if h.active["kitchen-light"] != first || len(h.added) != 1 {
		t.Fatalf("non-proxy retried: added %v", h.added)
	}
	h.step(t, entry("kitchen-light", "10.0.0.4", "version=2025.2.0"))
	if h.active["kitchen-light"] == first || !first.stopped || len(h.added) != 2 {
		t.Fatalf("new firmware not retried: added %v", h.added)
	}
}

func TestManagerBrowseErrorKeepsSources(t *testing.T) {
	h := newHarness(t, types.DiscoveryConfig{})
	h.step(t, entry("a", "10.0.0.1"))
	h.b.mu.Lock()
	h.b.err = errors.New("no multicast")
	h.b.mu.Unlock()
	if err := h.m.Step(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if h.ids() != "a" {
		t.Fatalf("sources = %s", h.ids())
	}
}

func TestManagerRunRemovesSourcesOnExit(t *testing.T) {
	h := newHarness(t, types.DiscoveryConfig{})
	h.b.set(entry("a", "10.0.0.1"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.m.Run(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for len(h.m.Sources()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if len(h.m.Sources()) != 0 || len(h.removed) != 1 {
		t.Fatalf("after Run: %d sources, removed %v", len(h.m.Sources()), h.removed)
	}
}

func TestDiscoveryConfigNormalize(t *testing.T) {
	c := types.DiscoveryConfig{MDNS: true}
	if err := c.Normalize(); err != nil || c.Interval != 60 || c.ForgetAfter != 3600 {
		t.Fatalf("defaults: %+v, %v", c, err)
	}
	for name, c := range map[string]types.DiscoveryConfig{
		"short interval": {MDNS: true, Interval: 5},
		"bad forget":     {MDNS: true, ForgetAfter: -2},
		"bad pattern":    {MDNS: true, Include: []string{"["}},
		"bad keepalive":  {MDNS: true, Keepalive: 1},
		"bad key":        {MDNS: true, Keys: map[string]string{"a": "not base64!"}},
		"short key":      {MDNS: true, Keys: map[string]string{"a": "c2hvcnQ="}},
	} {
		if err := c.Normalize(); err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "base64!") || strings.Contains(err.Error(), "c2hvcnQ") {
			t.Errorf("%s: error quotes the key: %v", name, err)
		}
	}
	off := types.DiscoveryConfig{Interval: 1}
	if err := off.Normalize(); err != nil {
		t.Errorf("disabled discovery validated: %v", err)
	}
}
