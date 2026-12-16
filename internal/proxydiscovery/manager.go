package proxydiscovery

import (
	"context"
	"net"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/avaksru/ble2homed/internal/esphome"
	"github.com/avaksru/ble2homed/internal/source"
	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

// Proxy is the source the manager keeps for a discovered device
// (an *esphome.ESPHomeSource created with esphome.WithDiscovered).
type Proxy interface {
	source.Source
	Online() bool
	// GaveUp reports that the device is not usable (not a Bluetooth proxy,
	// no key) and the source stopped connecting.
	GaveUp() bool
}

// Static is a configured source; a device that is one of them is not
// added again. *esphome.ESPHomeSource implements it.
type Static interface {
	ID() string
	Host() string
	DeviceMAC() string
}

// Factory creates the source of a discovered device. With a non-nil
// failure the source must not connect and report failure instead.
type Factory func(cfg types.ESPHomeSourceConfig, failure error) (Proxy, error)

// Options are the parts the manager works with.
type Options struct {
	Config  types.DiscoveryConfig // normalized
	Browser Browser
	Factory Factory
	Static  []Static
	// Add starts a new source and adds it to the source list; Remove
	// takes it out and stops it. Both are called from Run's goroutine.
	Add    func(Proxy)
	Remove func(Proxy)
	Logger zerolog.Logger
	Now    func() time.Time // for tests; time.Now by default
}

// Manager keeps a source for every allowed ESPHome device found over mDNS.
//
// Lifecycle: a device that answers a query and is not a configured source
// gets a source at once. A device that stops answering keeps its source,
// which reconnects on its own and shows offline; the source is removed only
// when it has been offline and silent on mDNS for Config.ForgetAfter (never
// with -1). A device that answers from a new address while its source is
// offline gets a new source on that address under the same ID. A device
// found to be no Bluetooth proxy, or encrypted without a key, keeps an
// offline source with the reason and is not tried again until its firmware
// version changes or ble2homed restarts.
type Manager struct {
	opt  Options
	keys map[string]string // normalized name or MAC -> key

	mu      sync.Mutex
	nodes   map[string]*tracked // by Node.Key
	skipped map[string]string   // devices not used, with the reason logged once
}

type tracked struct {
	node     Node
	src      Proxy
	lastSeen time.Time
}

// New creates a manager; Run starts it.
func New(opt Options) *Manager {
	if opt.Now == nil {
		opt.Now = time.Now
	}
	m := &Manager{
		opt:     opt,
		keys:    map[string]string{},
		nodes:   map[string]*tracked{},
		skipped: map[string]string{},
	}
	for name, key := range opt.Config.Keys {
		k := strings.ToLower(strings.TrimSpace(name))
		if mac := NormalizeMAC(k); mac != "" {
			k = mac
		}
		m.keys[k] = strings.TrimSpace(key)
	}
	return m
}

// Run queries at the configured interval until ctx ends; the sources it
// created are removed then.
func (m *Manager) Run(ctx context.Context) {
	interval := time.Duration(m.opt.Config.Interval) * time.Second
	if interval <= 0 {
		interval = time.Duration(types.DiscoveryDefaultInterval) * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	defer m.removeAll()
	var lastErr string
	for {
		if err := m.Step(ctx); err != nil && ctx.Err() == nil {
			if err.Error() != lastErr {
				m.opt.Logger.Warn().Err(err).Msg("mDNS discovery of ESPHome proxies failed")
			}
			lastErr = err.Error()
		} else {
			lastErr = ""
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Step runs one query and updates the sources.
func (m *Manager) Step(ctx context.Context) error {
	entries, err := m.opt.Browser.Browse(ctx)
	if err != nil {
		m.forget()
		return err
	}
	now := m.opt.Now()
	for _, e := range entries {
		n, ok := ParseEntry(e)
		if !ok {
			continue
		}
		m.update(n, now)
	}
	m.forget()
	return nil
}

func (m *Manager) update(n Node, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := n.Key()
	if !m.allowed(n.Name) {
		m.skip(key, n, "excluded by discovery.include/exclude")
		return
	}
	if s := m.staticMatch(n); s != "" {
		if t := m.nodes[key]; t != nil {
			// The configured source has learned the MAC by now.
			delete(m.nodes, key)
			m.opt.Remove(t.src)
		}
		m.skip(key, n, "configured as source "+s)
		return
	}
	delete(m.skipped, key)

	t := m.nodes[key]
	switch {
	case t == nil:
		m.opt.Logger.Info().Str("device", n.Name).Str("addr", net.JoinHostPort(n.Addr, strconv.Itoa(n.Port))).
			Str("version", n.Version).Str("mac", n.MAC).Bool("encrypted", n.Encrypted).
			Msg("Discovered ESPHome device")
	case t.node.Addr != n.Addr || t.node.Port != n.Port:
		if t.src.Online() {
			// Still connected at the old address (several addresses, or
			// the change has not reached the device yet): keep it.
			t.lastSeen = now
			return
		}
		m.opt.Logger.Info().Str("device", n.Name).Str("old", net.JoinHostPort(t.node.Addr, strconv.Itoa(t.node.Port))).
			Str("new", net.JoinHostPort(n.Addr, strconv.Itoa(n.Port))).Msg("ESPHome device moved, reconnecting")
		m.opt.Remove(t.src)
		t = nil
	case t.src.GaveUp() && t.node.Version != n.Version:
		m.opt.Logger.Info().Str("device", n.Name).Str("version", n.Version).
			Msg("ESPHome device has new firmware, trying it again")
		m.opt.Remove(t.src)
		t = nil
	default:
		t.lastSeen = now
		t.node = n
		return
	}

	src, err := m.newSource(n)
	if err != nil {
		delete(m.nodes, key)
		m.skip(key, n, err.Error())
		return
	}
	m.nodes[key] = &tracked{node: n, src: src, lastSeen: now}
	m.opt.Add(src)
}

func (m *Manager) newSource(n Node) (Proxy, error) {
	cfg := types.ESPHomeSourceConfig{
		Host:        n.Addr,
		Port:        n.Port,
		Name:        n.Name,
		Keepalive:   m.opt.Config.Keepalive,
		PassiveScan: m.opt.Config.PassiveScan,
		Key:         m.key(n),
	}
	var failure error
	if n.Encrypted && cfg.Key == "" {
		failure = esphome.ErrNoKey
	}
	return m.opt.Factory(cfg, failure)
}

// key finds the encryption key of a node by mDNS name, friendly name or MAC.
func (m *Manager) key(n Node) string {
	for _, k := range []string{strings.ToLower(n.Name), strings.ToLower(n.FriendlyName), n.MAC} {
		if k == "" {
			continue
		}
		if v, ok := m.keys[k]; ok {
			return v
		}
	}
	return ""
}

// forget removes the sources of devices that have been offline and absent
// from mDNS for longer than ForgetAfter.
func (m *Manager) forget() {
	after := m.opt.Config.ForgetAfter
	if after < 0 {
		return
	}
	if after == 0 {
		after = types.DiscoveryDefaultForgetAfter
	}
	limit := m.opt.Now().Add(-time.Duration(after) * time.Second)
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, t := range m.nodes {
		if t.lastSeen.Before(limit) && !t.src.Online() {
			m.opt.Logger.Info().Str("device", t.node.Name).Msg("ESPHome device is gone, removing its source")
			delete(m.nodes, key)
			m.opt.Remove(t.src)
		}
	}
}

func (m *Manager) removeAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, t := range m.nodes {
		delete(m.nodes, key)
		m.opt.Remove(t.src)
	}
}

// allowed applies the include and exclude patterns to the mDNS name.
func (m *Manager) allowed(name string) bool {
	name = strings.ToLower(name)
	match := func(patterns []string) bool {
		for _, p := range patterns {
			if ok, _ := path.Match(strings.ToLower(p), name); ok {
				return true
			}
		}
		return false
	}
	if len(m.opt.Config.Include) > 0 && !match(m.opt.Config.Include) {
		return false
	}
	return !match(m.opt.Config.Exclude)
}

// staticMatch returns the ID of the configured source the node is, if any:
// same host (address or name), same MAC, or same source ID.
func (m *Manager) staticMatch(n Node) string {
	id := esphome.SourceID(n.Name)
	for _, s := range m.opt.Static {
		h := strings.TrimSuffix(strings.ToLower(s.Host()), ".")
		switch {
		case h == n.Addr, h != "" && h == strings.ToLower(n.Host),
			h == strings.ToLower(n.Name)+".local", h == strings.ToLower(n.Name):
			return s.ID()
		case n.MAC != "" && NormalizeMAC(s.DeviceMAC()) == n.MAC:
			return s.ID()
		case id != "" && s.ID() == id:
			return s.ID()
		}
	}
	return ""
}

// skip logs once why a device is not used.
func (m *Manager) skip(key string, n Node, reason string) {
	if m.skipped[key] == reason {
		return
	}
	m.skipped[key] = reason
	m.opt.Logger.Info().Str("device", n.Name).Str("addr", n.Addr).Str("reason", reason).
		Msg("Discovered ESPHome device is not added")
}

// Sources returns the sources the manager keeps, for tests and diagnostics.
func (m *Manager) Sources() []Proxy {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Proxy, 0, len(m.nodes))
	for _, t := range m.nodes {
		out = append(out, t.src)
	}
	return out
}
