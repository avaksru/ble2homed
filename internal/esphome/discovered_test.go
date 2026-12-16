package esphome

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

// A discovered device that is not a usable proxy, or needs a key the source
// does not have, is tried once and then left alone: no reconnect loop.
func TestDiscoveredSourceGivesUp(t *testing.T) {
	cases := []struct {
		name    string
		proxy   *fakeProxy
		wantErr string
	}{
		{"not a Bluetooth proxy", &fakeProxy{name: "kitchen-light", features: FeaturePassiveScan}, "not a Bluetooth proxy"},
		{"encrypted, no key", &fakeProxy{name: "proxy", key: testKey}, "no key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakeProxy(t, tc.proxy)
			src, logs := newTestSource(t, p, types.ESPHomeSourceConfig{})
			src.discovered = true
			mustStart(t, src, context.Background())
			p.waitFor(t, "the attempt", func() bool { return src.GaveUp() })
			time.Sleep(100 * time.Millisecond) // several backoffs of the test source
			if n := p.sessionCount(); n != 1 {
				t.Errorf("%d sessions, want 1 (no retries)", n)
			}
			st := src.Status()
			if st.Online || !st.Discovered || !strings.Contains(st.LastError, tc.wantErr) {
				t.Errorf("status = %+v", st)
			}
			assertLog(t, logs, "\"level\":\"info\"", "is not used as a source")
		})
	}
}

// The device a non-proxy turned out to be stays visible in the status.
func TestDiscoveredNotProxyKeepsDeviceInfo(t *testing.T) {
	p := newFakeProxy(t, &fakeProxy{name: "kitchen-light", features: FeaturePassiveScan, deviceName: "kitchen-light"})
	src, _ := newTestSource(t, p, types.ESPHomeSourceConfig{})
	src.discovered = true
	mustStart(t, src, context.Background())
	p.waitFor(t, "the attempt", func() bool { return src.GaveUp() })
	if st := src.Status(); st.Name != "kitchen-light" || st.FeatureFlags != FeaturePassiveScan {
		t.Errorf("status = %+v", st)
	}
}

// A failed source does not dial at all.
func TestSourceWithFailure(t *testing.T) {
	cfg := types.ESPHomeSourceConfig{Host: "192.0.2.1", Name: "locked"}
	src, err := New(&cfg, zerolog.Nop(), WithDiscovered(), WithFailure(ErrNoKey))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(src.Stop)
	changed := make(chan struct{}, 1)
	src.OnStateChange(func() { changed <- struct{}{} })
	mustStart(t, src, context.Background())
	select {
	case <-changed:
	case <-time.After(2 * time.Second):
		t.Fatal("no state change")
	}
	st := src.Status()
	if !src.GaveUp() || st.Online || !st.Discovered || st.ID != "locked" || st.LastError != ErrNoKey.Error() {
		t.Errorf("status = %+v", st)
	}
}

// A static source keeps retrying a non-proxy as before.
func TestStaticSourceKeepsRetrying(t *testing.T) {
	p := newFakeProxy(t, &fakeProxy{name: "proxy", features: FeaturePassiveScan})
	src, _ := newTestSource(t, p, types.ESPHomeSourceConfig{})
	mustStart(t, src, context.Background())
	p.waitFor(t, "a retry", func() bool { return p.sessionCount() >= 2 })
	if src.GaveUp() || src.Status().Discovered {
		t.Error("static source gave up")
	}
}
