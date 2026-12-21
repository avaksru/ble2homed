package source

import (
	"hash/fnv"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
)

// Defaults of MergerConfig.
const (
	DefaultDedupWindow = 2 * time.Second
	DefaultHysteresis  = 6 // dB
	DefaultStaleAfter  = 30 * time.Second

	// rssiSmoothing is the weight of a new RSSI sample in the moving average
	// used to compare sources.
	rssiSmoothing = 0.3
	// recentPayloads is how many distinct payloads of a device are kept for
	// deduplication: devices alternate packets (advertisement and scan
	// response, several frame types), and copies from different sources
	// arrive interleaved.
	recentPayloads = 4
	// forgetAfter drops the state of a device that has not been heard from.
	forgetAfter = 10 * time.Minute
	// linkWindow is how long a source counts as hearing a device for Links;
	// longer than StaleAfter so sleepy sensors keep their links on the map.
	linkWindow = 5 * time.Minute
)

// MergerConfig tunes the merging of advertisements from several sources.
type MergerConfig struct {
	// DedupWindow is how long an advertisement with the same MAC and
	// payload counts as a copy of the one already processed.
	DedupWindow time.Duration
	// Hysteresis is the margin, in dB of the averaged RSSI, by which another
	// source must beat the current best source of a device to replace it.
	Hysteresis int
	// StaleAfter is how long a source may stay silent about a device before
	// it no longer counts as a candidate for the best source.
	StaleAfter time.Duration
}

func (c MergerConfig) withDefaults() MergerConfig {
	if c.DedupWindow <= 0 {
		c.DedupWindow = DefaultDedupWindow
	}
	if c.Hysteresis <= 0 {
		c.Hysteresis = DefaultHysteresis
	}
	if c.StaleAfter <= 0 {
		c.StaleAfter = DefaultStaleAfter
	}
	return c
}

// Merger combines the advertisements of several sources: copies of the same
// advertisement received by more than one source (or repeated by one source)
// within the dedup window are processed once, and every device is assigned
// the source that hears it best.
//
// The best source is chosen by a moving average of the RSSI with hysteresis,
// so a device between two proxies does not flap between them; a source that
// has not heard the device for StaleAfter is no longer a candidate.
//
// Merger is safe for concurrent use.
type Merger struct {
	cfg MergerConfig
	now func() time.Time

	mu        sync.Mutex
	devices   map[string]*mergeDevice
	lastSweep time.Time
}

type mergeDevice struct {
	payloads [recentPayloads]seenPayload
	next     int // slot for the next new payload
	sources  map[string]*sourceRSSI
	best     string
	name     string
	lastSeen time.Time
}

type seenPayload struct {
	hash uint64
	at   time.Time
}

type sourceRSSI struct {
	avg  float64
	last int
	at   time.Time
}

// NewMerger creates a Merger; zero fields of cfg take the defaults.
func NewMerger(cfg MergerConfig) *Merger {
	return &Merger{
		cfg:     cfg.withDefaults(),
		now:     time.Now,
		devices: make(map[string]*mergeDevice),
	}
}

// Accept records adv and reports whether it should be processed. A copy of
// an advertisement already processed within the dedup window returns false;
// it still updates the RSSI statistics of its source.
//
// For an accepted advertisement SourceID and RSSI are replaced with the best
// source of the device and the RSSI that source reported last, so a device
// keeps one stable source and signal level whichever proxy forwarded the
// packet first.
func (m *Merger) Accept(adv *types.Advertisement) bool {
	if adv.Addr == "" {
		return true
	}
	now := m.now()

	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweep(now)

	d := m.devices[adv.Addr]
	if d == nil {
		d = &mergeDevice{sources: make(map[string]*sourceRSSI)}
		m.devices[adv.Addr] = d
	}
	d.lastSeen = now
	m.observe(d, adv.SourceID, adv.RSSI, now)
	m.pickBest(d, now)

	newName := adv.Name != "" && adv.Name != d.name
	if adv.Name != "" {
		d.name = adv.Name
	}
	h := payloadHash(adv)
	for i := range d.payloads {
		p := &d.payloads[i]
		if !newName && p.hash == h && !p.at.IsZero() && now.Sub(p.at) < m.cfg.DedupWindow {
			return false
		}
	}
	d.payloads[d.next] = seenPayload{hash: h, at: now}
	d.next = (d.next + 1) % recentPayloads

	if best := d.sources[d.best]; best != nil {
		adv.SourceID = d.best
		adv.RSSI = best.last
	}
	return true
}

// Best returns the best source of a device and the RSSI it reported last.
func (m *Merger) Best(mac string) (id string, rssi int, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.devices[mac]
	if d == nil || d.best == "" {
		return "", 0, false
	}
	return d.best, d.sources[d.best].last, true
}

// Links returns the sources that heard the device within linkWindow, with
// the averaged RSSI of each (dBm, rounded). The MAC is matched regardless of
// case and separator. It returns nil for an unknown device.
func (m *Merger) Links(mac string) map[string]int {
	want := types.NormalizeMACForTopic(mac)
	now := m.now()

	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.devices[mac]
	if d == nil {
		for k, v := range m.devices {
			if types.NormalizeMACForTopic(k) == want {
				d = v
				break
			}
		}
	}
	if d == nil {
		return nil
	}
	links := make(map[string]int)
	for id, s := range d.sources {
		if now.Sub(s.at) < linkWindow {
			links[id] = int(math.Round(s.avg))
		}
	}
	if len(links) == 0 {
		return nil
	}
	return links
}

func (m *Merger) observe(d *mergeDevice, id string, rssi int, now time.Time) {
	s := d.sources[id]
	if s == nil || now.Sub(s.at) >= m.cfg.StaleAfter {
		// A new or long silent source starts its average afresh.
		d.sources[id] = &sourceRSSI{avg: float64(rssi), last: rssi, at: now}
		return
	}
	s.avg += rssiSmoothing * (float64(rssi) - s.avg)
	s.last = rssi
	s.at = now
}

// pickBest keeps the current best source unless it went stale or another
// fresh source beats its average by more than the hysteresis.
func (m *Merger) pickBest(d *mergeDevice, now time.Time) {
	var (
		top    string
		topAvg float64
	)
	for id, s := range d.sources {
		if now.Sub(s.at) >= m.cfg.StaleAfter {
			continue
		}
		if top == "" || s.avg > topAvg || (s.avg == topAvg && id < top) {
			top, topAvg = id, s.avg
		}
	}
	if top == "" {
		return
	}
	cur := d.sources[d.best]
	if cur == nil || now.Sub(cur.at) >= m.cfg.StaleAfter ||
		topAvg > cur.avg+float64(m.cfg.Hysteresis) {
		d.best = top
	}
}

// sweep forgets devices and sources not heard from for a while; it runs at
// most once a minute.
func (m *Merger) sweep(now time.Time) {
	if now.Sub(m.lastSweep) < time.Minute {
		return
	}
	m.lastSweep = now
	for mac, d := range m.devices {
		if now.Sub(d.lastSeen) >= forgetAfter {
			delete(m.devices, mac)
			continue
		}
		for id, s := range d.sources {
			if now.Sub(s.at) >= forgetAfter {
				delete(d.sources, id)
			}
		}
	}
}

// payloadHash identifies the content of an advertisement: manufacturer and
// service data, which carry the sensor values. The name and service UUIDs are
// left out because BlueZ merges the scan response into the advertisement
// while proxies forward the two packets separately; a packet without data
// (a bare scan response) is identified by its name and services.
func payloadHash(adv *types.Advertisement) uint64 {
	h := fnv.New64a()
	write := func(tag byte, b []byte) {
		var n [5]byte
		n[0] = tag
		l := len(b)
		n[1], n[2], n[3], n[4] = byte(l>>24), byte(l>>16), byte(l>>8), byte(l)
		h.Write(n[:])
		h.Write(b)
	}
	if len(adv.Manufacturer) == 0 && len(adv.ServiceData) == 0 {
		write('n', []byte(adv.Name))
		for _, s := range adv.Services {
			write('u', []byte(s))
		}
		return h.Sum64()
	}
	write('m', adv.Manufacturer)
	// Sources may list service data in a different order.
	sds := adv.ServiceData
	if !sort.SliceIsSorted(sds, func(i, j int) bool { return sds[i].UUID < sds[j].UUID }) {
		sds = append([]types.ServiceData(nil), sds...)
		sort.Slice(sds, func(i, j int) bool { return sds[i].UUID < sds[j].UUID })
	}
	for _, sd := range sds {
		write('k', []byte(sd.UUID))
		write('d', sd.Data)
	}
	return h.Sum64()
}
