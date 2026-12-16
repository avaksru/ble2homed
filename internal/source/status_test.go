package source

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

// statusSource is a fake proxy that reports its state.
type statusSource struct {
	fakeSource
	id string

	mu     sync.Mutex
	online bool
	err    string
	notify func()
}

func (s *statusSource) ID() string { return s.id }
func (s *statusSource) Status() types.SourceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return types.SourceStatus{ID: s.id, Type: types.SourceTypeESPHome, Online: s.online, LastError: s.err}
}
func (s *statusSource) OnStateChange(fn func()) { s.notify = fn }
func (s *statusSource) set(online bool, err string) {
	s.mu.Lock()
	s.online, s.err = online, err
	s.mu.Unlock()
	if s.notify != nil {
		s.notify()
	}
}

var (
	_ StatusReporter = (*statusSource)(nil)
	_ StateNotifier  = (*statusSource)(nil)
)

func TestMonitorSnapshot(t *testing.T) {
	plain := newFake()
	proxy := &statusSource{fakeSource: fakeSource{ch: make(chan types.Advertisement)}, id: "kitchen", online: true}
	m := NewMonitor([]Source{plain, proxy})
	c := newClock()
	m.now = c.now
	for _, e := range m.entries {
		e.prevAt = c.t
	}

	for i := 0; i < 50; i++ {
		m.Observe(1)
	}
	m.Observe(0)
	m.Observe(7) // out of range: ignored
	c.add(10 * time.Second)

	got := m.Snapshot()
	if len(got) != 2 {
		t.Fatalf("%d sources", len(got))
	}
	if s := got[0]; s.ID != "fake" || !s.Online || s.Total != 1 || s.Rate != 0.1 {
		t.Errorf("plain source: %+v", s)
	}
	if s := got[1]; s.ID != "kitchen" || s.Type != types.SourceTypeESPHome || !s.Online ||
		s.Total != 50 || s.Rate != 5 || s.LastSeen != c.t.Add(-10*time.Second).Unix() {
		t.Errorf("proxy: %+v", s)
	}
	// Snapshots within minRateInterval keep the last measured rate.
	m.Observe(1)
	c.add(time.Second)
	if s := m.Snapshot()[1]; s.Rate != 5 || s.Total != 51 {
		t.Errorf("rate re-measured too early: %+v", s)
	}
}

func TestMonitorChangedTracksStateOnly(t *testing.T) {
	proxy := &statusSource{fakeSource: fakeSource{ch: make(chan types.Advertisement)}, id: "p", online: true}
	m := NewMonitor([]Source{proxy})
	var notified int
	proxy.OnStateChange(func() {
		if m.Changed() {
			notified++
		}
	})

	if !m.Changed() {
		t.Error("the first call must report a change")
	}
	m.Observe(0)
	if m.Changed() {
		t.Error("a new advertisement is not a state change")
	}
	proxy.set(false, "connect: connection refused")
	proxy.set(false, "connect: connection refused")
	proxy.set(true, "")
	if notified != 2 {
		t.Errorf("%d changes reported, want 2 (offline, online)", notified)
	}
}

// TestTwoSourcesThroughMerger runs two fake proxies through Run, the monitor
// and the merger the way main wires them.
func TestTwoSourcesThroughMerger(t *testing.T) {
	ad := func(src string, rssi int, b byte) types.Advertisement {
		return types.Advertisement{
			Addr: "A4:C1:38:00:00:01", RSSI: rssi, SourceID: src,
			ServiceData: []types.ServiceData{{UUID: "0000fcd2-0000-1000-8000-00805f9b34fb", Data: []byte{0x40, b}}},
		}
	}
	a := newFake(ad("a", -80, 1), ad("a", -80, 2))
	b := newFake(ad("b", -50, 1), ad("b", -50, 2), ad("b", -50, 3))
	sources := []Source{a, b}
	mon := NewMonitor(sources)
	merger := NewMerger(MergerConfig{DedupWindow: time.Minute})

	var (
		mu  sync.Mutex
		got []types.Advertisement
		wg  sync.WaitGroup
	)
	for i, src := range sources {
		wg.Add(1)
		go func() {
			defer wg.Done()
			Run(context.Background(), src, zerolog.Nop(), func(adv types.Advertisement) {
				mon.Observe(i)
				mu.Lock()
				defer mu.Unlock()
				if merger.Accept(&adv) {
					got = append(got, adv)
				}
			})
		}()
		src.Stop()
	}
	wg.Wait()

	if len(got) != 3 {
		t.Fatalf("%d advertisements processed, want 3 distinct payloads: %+v", len(got), got)
	}
	st := mon.Snapshot()
	if st[0].Total != 2 || st[1].Total != 3 {
		t.Errorf("counters: %+v", st)
	}
	if id, _, _ := merger.Best("A4:C1:38:00:00:01"); id != "b" {
		t.Errorf("best source = %s, want b", id)
	}
}

func TestMonitorAddRemove(t *testing.T) {
	static := newFake()
	m := NewMonitor([]Source{static})
	found := &statusSource{fakeSource: fakeSource{ch: make(chan types.Advertisement)}, id: "found", online: true}
	observe := m.Add(found)
	observe()
	observe()
	m.Observe(0)
	got := m.Snapshot()
	if len(got) != 2 || got[0].ID != "fake" || got[1].ID != "found" || got[1].Total != 2 || got[0].Total != 1 {
		t.Fatalf("after Add: %+v", got)
	}
	if !m.Changed() {
		t.Error("first Changed after Add = false")
	}
	m.Remove(found)
	observe() // a late advertisement of a removed source is harmless
	if got := m.Snapshot(); len(got) != 1 || got[0].ID != "fake" {
		t.Fatalf("after Remove: %+v", got)
	}
	if !m.Changed() {
		t.Error("Changed after Remove = false")
	}
	m.Remove(found) // removing twice is a no-op
	if len(m.Snapshot()) != 1 {
		t.Error("second Remove changed the list")
	}
}
