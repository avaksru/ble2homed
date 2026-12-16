package source

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
)

// StatusReporter is implemented by sources that can describe their state.
// It is optional: a source without it is reported as online with only its ID.
type StatusReporter interface {
	// Status returns the state of the source. The counters (Rate, Total,
	// LastSeen) are filled in by Monitor and may be left zero.
	Status() types.SourceStatus
}

// StateNotifier is implemented by sources whose state changes on their own,
// such as a proxy that connects and disconnects.
type StateNotifier interface {
	// OnStateChange registers fn, called (from the source's goroutine) after
	// the source went online or offline. It must be called before Start.
	OnStateChange(fn func())
}

// minRateInterval is the shortest interval the advertisement rate is
// measured over; snapshots taken more often reuse the previous value.
const minRateInterval = 5 * time.Second

// Monitor counts the advertisements of every source and builds the source
// list for status/ble. Sources can be added and removed while it runs (the
// proxies found by discovery). It is safe for concurrent use.
type Monitor struct {
	static []*monitorEntry // the sources given to NewMonitor, for Observe
	now    func() time.Time

	mu      sync.Mutex
	entries []*monitorEntry // every source, in the order of the status list
	lastSig string          // state signature of the last Changed call
}

type monitorEntry struct {
	src Source
	sourceCounter
}

type sourceCounter struct {
	total    atomic.Uint64
	lastSeen atomic.Int64 // Unix seconds

	// guarded by Monitor.mu
	prevTotal uint64
	prevAt    time.Time
	rate      float64
}

// NewMonitor creates a monitor for the sources, indexed as in the slice.
func NewMonitor(sources []Source) *Monitor {
	m := &Monitor{now: time.Now}
	for _, src := range sources {
		m.static = append(m.static, m.add(src))
	}
	return m
}

func (m *Monitor) add(src Source) *monitorEntry {
	e := &monitorEntry{src: src}
	e.prevAt = m.now()
	m.mu.Lock()
	m.entries = append(m.entries, e)
	m.mu.Unlock()
	return e
}

// Add appends a source to the list and returns the function that counts
// its advertisements (the Observe of that source).
func (m *Monitor) Add(src Source) func() {
	e := m.add(src)
	return func() { m.observe(e) }
}

// Remove drops a source added with Add (or given to NewMonitor) from the
// list. Its counters are lost.
func (m *Monitor) Remove(src Source) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, e := range m.entries {
		if e.src == src {
			m.entries = append(m.entries[:i:i], m.entries[i+1:]...)
			return
		}
	}
}

// Observe counts an advertisement received from the source with index i
// in the slice given to NewMonitor.
func (m *Monitor) Observe(i int) {
	if i < 0 || i >= len(m.static) {
		return
	}
	m.observe(m.static[i])
}

func (m *Monitor) observe(e *monitorEntry) {
	e.total.Add(1)
	e.lastSeen.Store(m.now().Unix())
}

// Snapshot returns the state of all sources in configuration order.
func (m *Monitor) Snapshot() []types.SourceStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshot()
}

func (m *Monitor) snapshot() []types.SourceStatus {
	now := m.now()
	out := make([]types.SourceStatus, len(m.entries))
	for i, e := range m.entries {
		src := e.src
		st := types.SourceStatus{ID: src.ID(), Online: true}
		if r, ok := src.(StatusReporter); ok {
			st = r.Status()
			if st.ID == "" {
				st.ID = src.ID()
			}
		}
		c := &e.sourceCounter
		total := c.total.Load()
		if elapsed := now.Sub(c.prevAt); elapsed >= minRateInterval {
			c.rate = float64(total-c.prevTotal) / elapsed.Seconds()
			c.prevTotal, c.prevAt = total, now
		}
		st.Rate = float64(int64(c.rate*10+0.5)) / 10
		st.Total = total
		st.LastSeen = c.lastSeen.Load()
		out[i] = st
	}
	return out
}

// Changed reports whether a source went online or offline, or changed its
// identity or error, since the previous call. The first call reports true.
func (m *Monitor) Changed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	sig := StateSignature(m.snapshot())
	if sig == m.lastSig {
		return false
	}
	m.lastSig = sig
	return true
}

// StateSignature is a string that changes when the state of a source
// changes, ignoring the counters, which change all the time.
func StateSignature(list []types.SourceStatus) string {
	var b []byte
	for _, s := range list {
		b = append(b, s.ID...)
		b = append(b, 0)
		b = append(b, s.Type...)
		b = append(b, 0)
		if s.Online {
			b = append(b, '1')
		} else {
			b = append(b, '0')
		}
		for _, f := range []string{s.Host, s.Name, s.Version, s.Model, s.LastError} {
			b = append(b, 0)
			b = append(b, f...)
		}
		b = append(b, 0, byte(s.FeatureFlags>>24), byte(s.FeatureFlags>>16), byte(s.FeatureFlags>>8), byte(s.FeatureFlags))
		if s.Encrypted {
			b = append(b, 'e')
		}
		if s.Discovered {
			b = append(b, 'd')
		}
		b = append(b, '\n')
	}
	return string(b)
}
