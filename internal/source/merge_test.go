package source

import (
	"testing"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
)

// clock is a manual time source for Merger and Monitor.
type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock               { return &clock{t: time.Unix(1_800_000_000, 0)} }
func testMerger(c *clock) *Merger    { m := NewMerger(MergerConfig{}); m.now = c.now; return m }
func advert(src string, rssi int, svc ...byte) types.Advertisement {
	return types.Advertisement{
		Addr:        "A4:C1:38:00:00:01",
		RSSI:        rssi,
		SourceID:    src,
		ServiceData: []types.ServiceData{{UUID: "0000fcd2-0000-1000-8000-00805f9b34fb", Data: svc}},
	}
}

func TestMergerDropsCopiesFromOtherSources(t *testing.T) {
	c := newClock()
	m := testMerger(c)

	a := advert("proxy-a", -70, 0x40, 0x01)
	if !m.Accept(&a) {
		t.Fatal("first copy was dropped")
	}
	c.add(30 * time.Millisecond)
	b := advert("proxy-b", -60, 0x40, 0x01)
	if m.Accept(&b) {
		t.Error("the same advertisement from a second source was processed again")
	}
	// The same payload again within the window, from the first source.
	c.add(500 * time.Millisecond)
	a2 := advert("proxy-a", -71, 0x40, 0x01)
	if m.Accept(&a2) {
		t.Error("a repeat within the window was processed again")
	}
	// After the window the unchanged payload is processed once more.
	c.add(DefaultDedupWindow)
	a3 := advert("local", -80, 0x40, 0x01)
	if !m.Accept(&a3) {
		t.Error("the payload was dropped after the dedup window")
	}
}

func TestMergerKeepsDifferentPayloads(t *testing.T) {
	c := newClock()
	m := testMerger(c)
	a := advert("proxy-a", -70, 0x40, 0x01)
	b := advert("proxy-b", -70, 0x40, 0x02)
	if !m.Accept(&a) || !m.Accept(&b) {
		t.Error("advertisements with different payloads must both be processed")
	}
	// Another device with the same payload is not a copy either.
	o := advert("proxy-b", -70, 0x40, 0x01)
	o.Addr = "A4:C1:38:00:00:02"
	if !m.Accept(&o) {
		t.Error("the same payload from another device was dropped")
	}
}

func TestMergerDedupsInterleavedPackets(t *testing.T) {
	c := newClock()
	m := testMerger(c)
	// Two packet kinds of one device, forwarded by two proxies interleaved.
	seq := []types.Advertisement{
		advert("a", -70, 1), advert("a", -70, 2),
		advert("b", -75, 1), advert("b", -75, 2),
	}
	got := 0
	for i := range seq {
		if m.Accept(&seq[i]) {
			got++
		}
		c.add(10 * time.Millisecond)
	}
	if got != 2 {
		t.Errorf("%d advertisements processed, want 2", got)
	}
}

func TestMergerMatchesLocalAndProxyForms(t *testing.T) {
	c := newClock()
	m := testMerger(c)
	// BlueZ merges the scan response (name) into the advertisement and may
	// order service data differently than the raw AD of a proxy.
	local := types.Advertisement{
		Addr: "A4:C1:38:00:00:01", Name: "ATC_000001", RSSI: -60, SourceID: "local",
		Services: []string{"0000181a-0000-1000-8000-00805f9b34fb"},
		ServiceData: []types.ServiceData{
			{UUID: "0000fe95-0000-1000-8000-00805f9b34fb", Data: []byte{9}},
			{UUID: "0000181a-0000-1000-8000-00805f9b34fb", Data: []byte{1, 2}},
		},
	}
	proxy := types.Advertisement{
		Addr: "A4:C1:38:00:00:01", RSSI: -80, SourceID: "proxy",
		ServiceData: []types.ServiceData{
			{UUID: "0000181a-0000-1000-8000-00805f9b34fb", Data: []byte{1, 2}},
			{UUID: "0000fe95-0000-1000-8000-00805f9b34fb", Data: []byte{9}},
		},
	}
	if !m.Accept(&local) {
		t.Fatal("local copy dropped")
	}
	if m.Accept(&proxy) {
		t.Error("the proxy copy of the local advertisement was processed again")
	}
}

func TestMergerForwardsNewNameWithDuplicatePayload(t *testing.T) {
	c := newClock()
	m := testMerger(c)
	unnamed := advert("proxy", -70, 1)
	if !m.Accept(&unnamed) {
		t.Fatal("first advertisement dropped")
	}
	named := advert("local", -60, 1)
	named.Name = "iTAG"
	if !m.Accept(&named) {
		t.Fatal("advertisement with a newly discovered name was dropped")
	}
	duplicate := advert("local", -60, 1)
	duplicate.Name = "iTAG"
	if m.Accept(&duplicate) {
		t.Fatal("repeated name and payload should still be deduplicated")
	}
}

func TestMergerAttributesBestSource(t *testing.T) {
	c := newClock()
	m := testMerger(c)
	// Proxy b hears the device better, but its copy arrives second.
	a := advert("a", -80, 1)
	m.Accept(&a)
	b := advert("b", -55, 1)
	m.Accept(&b)
	c.add(DefaultDedupWindow)

	next := advert("a", -81, 2)
	if !m.Accept(&next) {
		t.Fatal("new payload dropped")
	}
	if next.SourceID != "b" || next.RSSI != -55 {
		t.Errorf("accepted advertisement carries %s/%d, want b/-55", next.SourceID, next.RSSI)
	}
	if id, rssi, ok := m.Best(next.Addr); !ok || id != "b" || rssi != -55 {
		t.Errorf("Best = %s, %d, %v", id, rssi, ok)
	}
}

func TestMergerHysteresis(t *testing.T) {
	c := newClock()
	m := testMerger(c)
	feed := func(src string, rssi int) {
		a := advert(src, rssi, byte(c.t.UnixNano()>>20))
		m.Accept(&a)
		c.add(100 * time.Millisecond)
	}
	best := func() string { id, _, _ := m.Best("A4:C1:38:00:00:01"); return id }

	feed("a", -70)
	feed("b", -72)
	if best() != "a" {
		t.Fatalf("best = %s, want a", best())
	}
	// b becomes slightly better: within the hysteresis, no switch.
	for i := 0; i < 20; i++ {
		feed("a", -70)
		feed("b", -66)
	}
	if best() != "a" {
		t.Errorf("switched to %s on a %d dB difference", best(), 4)
	}
	// Noise around the same level does not flap either.
	for i := 0; i < 20; i++ {
		feed("a", -70+i%2*6)
		feed("b", -64-i%2*6)
	}
	if best() != "a" {
		t.Errorf("flapped to %s on noisy samples", best())
	}
	// A clear improvement switches after the average catches up.
	for i := 0; i < 20; i++ {
		feed("a", -75)
		feed("b", -55)
	}
	if best() != "b" {
		t.Errorf("best = %s after b was 20 dB better", best())
	}
}

func TestMergerSwitchesFromStaleSource(t *testing.T) {
	c := newClock()
	m := testMerger(c)
	a := advert("a", -50, 1)
	m.Accept(&a)
	c.add(time.Second)
	b := advert("b", -90, 2)
	m.Accept(&b)
	if id, _, _ := m.Best(a.Addr); id != "a" {
		t.Fatalf("best = %s, want a", id)
	}
	// a goes offline; b keeps reporting.
	for i := 0; i < 40; i++ {
		c.add(time.Second)
		b := advert("b", -90, byte(3+i))
		m.Accept(&b)
	}
	if id, rssi, _ := m.Best(a.Addr); id != "b" || rssi != -90 {
		t.Errorf("best = %s/%d after a went silent, want b/-90", id, rssi)
	}
}

func TestMergerForgetsOldDevices(t *testing.T) {
	c := newClock()
	m := testMerger(c)
	a := advert("a", -50, 1)
	m.Accept(&a)
	c.add(forgetAfter + time.Minute)
	o := advert("a", -50, 1)
	o.Addr = "A4:C1:38:00:00:09"
	m.Accept(&o)
	if _, _, ok := m.Best(a.Addr); ok {
		t.Error("a device not seen for a long time is still tracked")
	}
	if len(m.devices) != 1 {
		t.Errorf("%d devices tracked, want 1", len(m.devices))
	}
}

func TestMergerLinksListFreshSources(t *testing.T) {
	c := newClock()
	m := testMerger(c)
	if m.Links("a4:c1:38:00:00:01") != nil {
		t.Fatal("an unknown device has links")
	}
	a := advert("proxy-a", -70, 0x40, 0x01)
	b := advert("local", -81, 0x40, 0x02)
	m.Accept(&a)
	m.Accept(&b)

	// The MAC is matched regardless of case and separator.
	links := m.Links("a4-c1-38-00-00-01")
	if len(links) != 2 || links["proxy-a"] != -70 || links["local"] != -81 {
		t.Fatalf("links = %v", links)
	}

	// A source silent for linkWindow no longer hears the device.
	c.add(linkWindow)
	a2 := advert("proxy-a", -60, 0x40, 0x03)
	m.Accept(&a2)
	links = m.Links("A4:C1:38:00:00:01")
	if len(links) != 1 || links["proxy-a"] != -60 {
		t.Errorf("after local went stale links = %v", links)
	}
}
