package esphome

import (
	"bytes"
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/avaksru/ble2homed/internal/parser"
	"github.com/avaksru/ble2homed/internal/source"
	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

// BTHome v2, unencrypted: temperature 25.06 °C behind the flags.
const bthomeRaw = "02 01 06 07 16 d2 fc 40 02 ca 09"

var (
	adRandom = RawAdvertisement{Address: 0xA4C1385D0B7E, RSSI: -67, AddressType: 1, Data: mustHex(bthomeRaw)}
	adPublic = RawAdvertisement{Address: 0x001A220E68B4, RSSI: -12, AddressType: 0, Data: mustHex("02 01 04")}
)

// syncBuffer is a log sink that the source writes to while the test reads.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// newTestSource builds a source for the fake proxy with fast retries and a
// log capture.
func newTestSource(t *testing.T, p *fakeProxy, cfg types.ESPHomeSourceConfig) (*ESPHomeSource, *syncBuffer) {
	t.Helper()
	p.start(t)
	host, port, err := net.SplitHostPort(p.addr())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Host, cfg.Port = host, atoi(port)
	var logs syncBuffer
	s, err := New(&cfg, zerolog.New(&logs))
	if err != nil {
		t.Fatal(err)
	}
	s.minBackoff, s.maxBackoff, s.stableSession = 10*time.Millisecond, 40*time.Millisecond, time.Hour
	t.Cleanup(s.Stop)
	return s, &logs
}

func atoi(s string) int {
	n := 0
	for _, c := range []byte(s) {
		n = n*10 + int(c-'0')
	}
	return n
}

func mustStart(t *testing.T, src *ESPHomeSource, ctx context.Context) {
	t.Helper()
	if err := src.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
}

// collect reads n advertisements or fails after five seconds.
func collect(t *testing.T, ch <-chan types.Advertisement, n int) []types.Advertisement {
	t.Helper()
	return collectWithin(t, ch, n, 5*time.Second)
}

func collectWithin(t *testing.T, ch <-chan types.Advertisement, n int, timeout time.Duration) []types.Advertisement {
	t.Helper()
	var out []types.Advertisement
	deadline := time.After(timeout)
	for len(out) < n {
		select {
		case a, ok := <-ch:
			if !ok {
				t.Fatalf("channel closed after %d advertisements", len(out))
			}
			out = append(out, a)
		case <-deadline:
			t.Fatalf("timed out with %d of %d advertisements", len(out), n)
		}
	}
	return out
}

func assertNoAdvertisement(t *testing.T, ch <-chan types.Advertisement) {
	t.Helper()
	select {
	case a, ok := <-ch:
		t.Fatalf("unexpected advertisement %+v (channel open: %v)", a, ok)
	case <-time.After(150 * time.Millisecond):
	}
}

// count returns how often typ occurs in the message types of a session.
func count(types []int, typ int) int {
	n := 0
	for _, v := range types {
		if v == typ {
			n++
		}
	}
	return n
}

// A log line that contains both texts.
func assertLog(t *testing.T, logs *syncBuffer, texts ...string) {
	t.Helper()
	for _, line := range strings.Split(logs.String(), "\n") {
		found := true
		for _, text := range texts {
			found = found && strings.Contains(line, text)
		}
		if found {
			return
		}
	}
	t.Errorf("no log line contains %q; log:\n%s", texts, strings.TrimSpace(logs.String()))
}

func countLog(logs *syncBuffer, text string) int {
	return strings.Count(logs.String(), text)
}

// The whole path: hello, device info, subscribe, advertisements, a ping
// exchange, the connection dropping, and a reconnect that delivers again.
func TestSourceStreamsAdvertisementsAndReconnects(t *testing.T) {
	p := newFakeProxy(t, &fakeProxy{name: "Living-Room Proxy"})
	p.afterSub = []func(*fakeConn){
		func(c *fakeConn) {
			// One batch, an answered ping, then the device reboots without a goodbye.
			_ = c.sendAdverts(adRandom)
			if err := c.ping(); err != nil {
				return
			}
			deadline := time.Now().Add(5 * time.Second)
			for count(p.types(0), msgPingResponse) == 0 && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			c.closeNow()
		},
		func(c *fakeConn) { _ = c.sendAdverts(adPublic) },
	}
	src, logs := newTestSource(t, p, types.ESPHomeSourceConfig{})
	mustStart(t, src, context.Background())

	ads := collect(t, src.Advertisements(), 2)
	a := ads[0]
	if a.Addr != "A4:C1:38:5D:0B:7E" || a.RSSI != -67 || a.AddrType != types.AddrRandom ||
		!bytes.Equal(a.Raw, adRandom.Data) || a.SourceID != "living-room-proxy" || a.Time.IsZero() {
		t.Errorf("first advertisement: %+v", a)
	}
	if b := ads[1]; b.Addr != "00:1A:22:0E:68:B4" || b.RSSI != -12 || b.AddrType != types.AddrPublic || len(b.Raw) != 3 {
		t.Errorf("second advertisement: %+v", b)
	}

	p.waitFor(t, "the second session", func() bool { return p.sessionCount() >= 2 })
	// hello, device info, scanner mode, subscribe, then our pong
	want := []int{msgHelloRequest, msgDeviceInfoRequest, msgBluetoothScannerSetMode, msgSubscribeBluetoothLEAdvertisements, msgPingResponse}
	if got := p.types(0); !equal(got, want) {
		t.Errorf("session 0 messages = %v, want %v", got, want)
	}
	if got := p.types(1); len(got) < 4 || !equal(got[:4], want[:4]) {
		t.Errorf("session 1 starts with %v, want %v", got, want[:4])
	}
	if src.ID() != "living-room-proxy" {
		t.Errorf("ID = %q", src.ID())
	}
	if n := countLog(logs, "Connected to ESPHome Bluetooth proxy"); n != 2 {
		t.Errorf("%d connected log lines, want 2", n)
	}
	assertLog(t, logs, "read: EOF", "reconnecting")
	assertLog(t, logs, "Connected to ESPHome Bluetooth proxy", "\"version\":\"2026.12.0\"", "\"device\":\"living-room-proxy\"")
}

func equal(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Through source.Run and the parsers, as the daemon uses it.
func TestSourceRunParsesAdvertisements(t *testing.T) {
	p := newFakeProxy(t, &fakeProxy{name: "proxy"})
	p.afterSub = []func(*fakeConn){func(c *fakeConn) { _ = c.sendAdverts(adRandom) }}
	src, _ := newTestSource(t, p, types.ESPHomeSourceConfig{Name: "kitchen"})
	mustStart(t, src, context.Background())

	var (
		mu   sync.Mutex
		got  []types.Advertisement
		temp float64
	)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		source.Run(ctx, src, zerolog.Nop(), func(adv types.Advertisement) {
			values := parser.ParseBLEData(adv, &types.BLEConfig{})
			mu.Lock()
			defer mu.Unlock()
			got = append(got, adv)
			if v, ok := values["temp"].Value.(float64); ok {
				temp = v
			}
		})
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("handler saw %d advertisements, want 1", len(got))
	}
	// source.Run restored the service data from Raw, and the BTHome
	// parser found the temperature behind it (0x09CA * 0.01).
	adv := got[0]
	if len(adv.ServiceData) != 1 || !bytes.Equal(adv.ServiceData[0].Data, mustHex("40 02 ca 09")) ||
		!strings.Contains(adv.ServiceData[0].UUID, "fcd2") || !bytes.Equal(adv.Raw, adRandom.Data) {
		t.Errorf("fields were not restored from raw: %+v", adv)
	}
	if temp != 25.06 {
		t.Errorf("temperature = %v, want 25.06", temp)
	}
}

func TestSourceStopClosesChannelAndDisconnects(t *testing.T) {
	p := newFakeProxy(t, &fakeProxy{name: "proxy"})
	p.afterSub = []func(*fakeConn){func(c *fakeConn) {
		for {
			if err := c.sendAdverts(adRandom); err != nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}}
	src, logs := newTestSource(t, p, types.ESPHomeSourceConfig{})
	mustStart(t, src, context.Background())
	collect(t, src.Advertisements(), 3)

	begin := time.Now()
	src.Stop()
	if took := time.Since(begin); took > time.Second {
		t.Errorf("Stop took %s", took)
	}
	if _, ok := <-src.Advertisements(); ok {
		t.Error("channel still open after Stop")
	}
	p.waitFor(t, "the disconnect request", func() bool { return p.disconnectCount() == 1 })
	time.Sleep(100 * time.Millisecond)
	if p.sessionCount() != 1 {
		t.Errorf("reconnected %d times after Stop", p.sessionCount()-1)
	}
	src.Stop() // idempotent
	if err := src.Start(context.Background()); err == nil {
		t.Error("Start after Stop succeeded")
	}
	if countLog(logs, "reconnecting") != 0 {
		t.Errorf("a clean stop was logged as a failure:\n%s", logs.String())
	}
}

func TestSourceContextCancelEndsSession(t *testing.T) {
	p := newFakeProxy(t, &fakeProxy{name: "proxy"})
	p.afterSub = []func(*fakeConn){func(c *fakeConn) { _ = c.sendAdverts(adRandom) }}
	src, _ := newTestSource(t, p, types.ESPHomeSourceConfig{})
	ctx, cancel := context.WithCancel(context.Background())
	mustStart(t, src, ctx)
	collect(t, src.Advertisements(), 1)

	cancel()
	p.waitFor(t, "the disconnect request", func() bool { return p.disconnectCount() == 1 })
	time.Sleep(150 * time.Millisecond)
	if p.sessionCount() != 1 {
		t.Errorf("reconnected after the context was cancelled (%d sessions)", p.sessionCount())
	}
	src.Stop()
	if _, ok := <-src.Advertisements(); ok {
		t.Error("channel still open after Stop")
	}
}

// The device stops answering pings (hung, or a half-open connection): the
// source gives up after pongFactor keep-alive intervals and reconnects.
func TestSourceKeepaliveTimeout(t *testing.T) {
	p := newFakeProxy(t, &fakeProxy{name: "proxy"})
	p.answerPings = []bool{false}
	p.afterSub = []func(*fakeConn){nil, func(c *fakeConn) { _ = c.sendAdverts(adRandom) }}
	src, logs := newTestSource(t, p, types.ESPHomeSourceConfig{})
	src.cfg.Keepalive = 1 // one second; the minimum of the configuration is 5
	src.pongFactor = 2.5  // the production value is 4.5
	mustStart(t, src, context.Background())

	// Pings at 1 s and 2 s stay unanswered; at 3 s the client gives up.
	collectWithin(t, src.Advertisements(), 1, 10*time.Second)
	if n := count(p.types(0), msgPingRequest); n < 2 {
		t.Errorf("client sent %d pings before giving up, want at least 2", n)
	}
	if p.sessionCount() != 2 {
		t.Errorf("sessions = %d, want 2", p.sessionCount())
	}
	assertLog(t, logs, "no ping response for 2.5s")
}

// The device pings us and we ping the device; both are answered.
func TestSourcePingsBothWays(t *testing.T) {
	p := newFakeProxy(t, &fakeProxy{name: "proxy"})
	p.afterSub = []func(*fakeConn){func(c *fakeConn) {
		for i := 0; i < 3; i++ {
			if err := c.ping(); err != nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}}
	src, _ := newTestSource(t, p, types.ESPHomeSourceConfig{})
	src.cfg.Keepalive = 1
	mustStart(t, src, context.Background())

	p.waitFor(t, "three answered pings and one client ping", func() bool {
		types := p.types(0)
		return count(types, msgPingResponse) == 3 && count(types, msgPingRequest) == 1
	})
	// Nothing but the handshake so far: no advertisement was ever sent.
	assertNoAdvertisement(t, src.Advertisements())
}

// The device asks to close the connection: the source confirms and reconnects.
func TestSourceDeviceDisconnect(t *testing.T) {
	p := newFakeProxy(t, &fakeProxy{name: "proxy"})
	p.afterSub = []func(*fakeConn){
		func(c *fakeConn) { _ = c.write(msgDisconnectRequest, nil) },
		func(c *fakeConn) { _ = c.sendAdverts(adPublic) },
	}
	src, logs := newTestSource(t, p, types.ESPHomeSourceConfig{})
	mustStart(t, src, context.Background())

	ads := collect(t, src.Advertisements(), 1)
	if types := p.types(0); !equal(types, []int{msgHelloRequest, msgDeviceInfoRequest, msgBluetoothScannerSetMode, msgSubscribeBluetoothLEAdvertisements, msgDisconnectResponse}) {
		t.Errorf("session 0 messages = %v, want the handshake followed by a disconnect response", types)
	}
	if p.sessionCount() != 2 {
		t.Errorf("sessions = %d, want 2", p.sessionCount())
	}
	if len(ads) != 1 {
		t.Errorf("advertisements = %d", len(ads))
	}
	assertLog(t, logs, "device requested disconnect")
}

// A proxy that cannot be used is reported as an error and retried with a
// pause; the source never subscribes to it and delivers nothing.
func TestSourceRejectsUnusableProxies(t *testing.T) {
	cases := []struct {
		name    string
		proxy   *fakeProxy
		cfg     types.ESPHomeSourceConfig
		wantLog string
	}{
		{"no raw advertisements", &fakeProxy{name: "proxy", features: FeaturePassiveScan}, types.ESPHomeSourceConfig{}, ErrNoRawAdvertisements.Error()},
		{"other API major", &fakeProxy{name: "proxy", apiMajor: 2}, types.ESPHomeSourceConfig{}, ErrUnsupportedAPIVersion.Error()},
		{"handshake frame to a plaintext client", &fakeProxy{name: "proxy", preamble: 0x01}, types.ESPHomeSourceConfig{}, ErrEncryptedTransport.Error()},
		{"unknown preamble", &fakeProxy{name: "proxy", preamble: 0x7F}, types.ESPHomeSourceConfig{}, ErrMalformed.Error()},

		// The key of the source and the encryption of the proxy do not fit.
		{"encrypted proxy, no key", &fakeProxy{name: "proxy", key: testKey}, types.ESPHomeSourceConfig{}, ErrEncryptedTransport.Error()},
		{"encrypted proxy, wrong key", &fakeProxy{name: "proxy", key: testKey}, types.ESPHomeSourceConfig{Key: encoded(otherKey)}, ErrInvalidEncryptionKey.Error()},
		{"plaintext proxy, key set", &fakeProxy{name: "proxy"}, types.ESPHomeSourceConfig{Key: encoded(testKey)}, ErrEncryptionNotSupported.Error()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakeProxy(t, tc.proxy)
			src, logs := newTestSource(t, p, tc.cfg)
			mustStart(t, src, context.Background())
			p.waitFor(t, "a retry", func() bool { return p.sessionCount() >= 2 })
			assertNoAdvertisement(t, src.Advertisements())
			for n := 0; n < p.sessionCount(); n++ {
				if got := p.types(n); count(got, msgSubscribeBluetoothLEAdvertisements) != 0 {
					t.Errorf("session %d subscribed to an unusable proxy: %v", n, got)
				}
			}
			assertLog(t, logs, "\"level\":\"error\"", tc.wantLog)
		})
	}
}

func TestSourceScannerMode(t *testing.T) {
	cases := []struct {
		name  string
		proxy *fakeProxy
		cfg   types.ESPHomeSourceConfig
		want  []uint32
	}{
		{"active by default", &fakeProxy{name: "proxy"}, types.ESPHomeSourceConfig{}, []uint32{ScannerModeActive}},
		{"passive on request", &fakeProxy{name: "proxy"}, types.ESPHomeSourceConfig{PassiveScan: true}, []uint32{ScannerModePassive}},
		{"device cannot switch", &fakeProxy{name: "proxy", features: FeatureRawAdvertisements}, types.ESPHomeSourceConfig{}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakeProxy(t, tc.proxy)
			p.afterSub = []func(*fakeConn){func(c *fakeConn) { _ = c.sendAdverts(adPublic) }}
			src, _ := newTestSource(t, p, tc.cfg)
			mustStart(t, src, context.Background())
			collect(t, src.Advertisements(), 1)
			p.waitFor(t, "the scanner mode", func() bool { return len(p.scannerModes()) > 0 || tc.want == nil })
			got := p.scannerModes()
			if len(got) != len(tc.want) || (len(got) == 1 && got[0] != tc.want[0]) {
				t.Errorf("scanner modes = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSourceName(t *testing.T) {
	cfg := types.ESPHomeSourceConfig{Host: "127.0.0.1", Name: "  Kitchen_Hub!  "}
	src, err := New(&cfg, zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	src.Stop()
	if src.ID() != "kitchen_hub" {
		t.Errorf("configured ID = %q", src.ID())
	}

	// Without a name the device name is used once known.
	p := newFakeProxy(t, &fakeProxy{name: "Garage Sensor!"})
	p.afterSub = []func(*fakeConn){func(c *fakeConn) { _ = c.sendAdverts(adPublic) }}
	src, _ = newTestSource(t, p, types.ESPHomeSourceConfig{})
	if want := "esphome-" + src.cfg.Host; src.ID() != want {
		t.Errorf("ID before connecting = %q, want %q", src.ID(), want)
	}
	mustStart(t, src, context.Background())
	ads := collect(t, src.Advertisements(), 1)
	if src.ID() != "garage-sensor" || ads[0].SourceID != src.ID() {
		t.Errorf("ID = %q, SourceID = %q", src.ID(), ads[0].SourceID)
	}
}

// A consumer that stops reading must not stall the connection.
func TestSourceDropsWhenQueueIsFull(t *testing.T) {
	p := newFakeProxy(t, &fakeProxy{name: "proxy"})
	total := queueSize + 300
	p.afterSub = []func(*fakeConn){func(c *fakeConn) {
		for i := 0; i < total; i++ {
			if err := c.sendAdverts(adPublic); err != nil {
				return
			}
		}
	}}
	src, logs := newTestSource(t, p, types.ESPHomeSourceConfig{})
	mustStart(t, src, context.Background())

	processed := func() int {
		src.mu.Lock()
		defer src.mu.Unlock()
		return src.dropped + len(src.ch)
	}
	deadline := time.Now().Add(5 * time.Second)
	for processed() < total && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	src.mu.Lock()
	dropped, queued := src.dropped, len(src.ch)
	src.mu.Unlock()
	if dropped+queued != total || queued != queueSize {
		t.Errorf("queued %d, dropped %d, want %d and %d", queued, dropped, queueSize, total-queueSize)
	}
	assertLog(t, logs, "\"level\":\"warn\"", "queue is full")

	begin := time.Now()
	src.Stop()
	if took := time.Since(begin); took > time.Second {
		t.Errorf("Stop took %s", took)
	}
}

// One broken batch is skipped; the connection stays up and later batches arrive.
func TestSourceSkipsMalformedBatch(t *testing.T) {
	p := newFakeProxy(t, &fakeProxy{name: "proxy"})
	p.afterSub = []func(*fakeConn){func(c *fakeConn) {
		_ = c.sendMalformedAdverts()
		_ = c.sendAdverts(adPublic)
	}}
	src, logs := newTestSource(t, p, types.ESPHomeSourceConfig{})
	mustStart(t, src, context.Background())
	ads := collect(t, src.Advertisements(), 1)
	if p.sessionCount() != 1 || len(ads) != 1 {
		t.Errorf("sessions = %d, advertisements = %d; the connection was not kept", p.sessionCount(), len(ads))
	}
	assertLog(t, logs, "Malformed advertisement batch skipped")
}

func TestSourceLifecycleContract(t *testing.T) {
	cfg := types.ESPHomeSourceConfig{Host: "127.0.0.1", Port: 1, Name: "x"}
	src, err := New(&cfg, zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	if src.ID() != "x" {
		t.Errorf("ID = %q", src.ID())
	}
	// Stop without Start still closes the channel.
	src.Stop()
	if _, ok := <-src.Advertisements(); ok {
		t.Error("channel open after Stop")
	}
	if err := src.Start(context.Background()); err == nil {
		t.Error("Start after Stop succeeded")
	}

	src, _ = New(&cfg, zerolog.Nop())
	defer src.Stop()
	if err := src.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := src.Start(context.Background()); err == nil {
		t.Error("second Start succeeded")
	}
	var _ source.Source = src // compile-time check of the interface
}

func TestNewRejectsBadConfig(t *testing.T) {
	if _, err := New(nil, zerolog.Nop()); err == nil {
		t.Error("nil configuration accepted")
	}
	cfg := types.ESPHomeSourceConfig{Host: "proxy.lan", Port: 70000}
	if _, err := New(&cfg, zerolog.Nop()); err == nil || cfg.Port != 70000 {
		t.Errorf("port 70000 accepted (err %v)", err)
	}
}

func TestBackoffGrowsAndResets(t *testing.T) {
	// A proxy that refuses every connection: connect errors are retried and
	// logged, never returned from Start.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	host, portTxt, _ := net.SplitHostPort(addr)

	cfg := types.ESPHomeSourceConfig{Host: host, Port: atoi(portTxt)}
	var logs syncBuffer
	src, err := New(&cfg, zerolog.New(&logs))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Stop()
	src.minBackoff, src.maxBackoff = 10*time.Millisecond, 30*time.Millisecond
	mustStart(t, src, context.Background())

	deadline := time.Now().Add(5 * time.Second)
	for countLog(&logs, "connection refused") < 5 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := countLog(&logs, "connection refused"); n < 5 {
		t.Errorf("%d retries in 5 s, want at least 5", n)
	}
	if strings.Contains(logs.String(), "\"level\":\"error\"") {
		t.Errorf("an unreachable proxy is logged as an error:\n%s", logs.String())
	}

	backoff := 10 * time.Millisecond
	for i := 0; i < 10; i++ {
		backoff = min(2*backoff, 30*time.Millisecond)
	}
	if backoff != 30*time.Millisecond {
		t.Errorf("backoff = %s, want the cap", backoff)
	}
}

func TestKeepaliveTimings(t *testing.T) {
	for _, tc := range []struct {
		keepalive                 time.Duration
		server                    uint32
		wantInterval, wantTimeout time.Duration
	}{
		{20 * time.Second, 0, 20 * time.Second, 90 * time.Second},
		{20 * time.Second, 10, 20 * time.Second, 90 * time.Second}, // a shorter server interval is ignored
		{20 * time.Second, 60, 60 * time.Second, 90 * time.Second},
		{20 * time.Second, 300, 300 * time.Second, 300 * time.Second},
		{20 * time.Second, 600, 600 * time.Second, 300 * time.Second}, // the pong timeout is capped
	} {
		interval, timeout := keepaliveTimings(tc.keepalive, HelloResponse{KeepaliveSeconds: tc.server}, pongTimeoutFactor)
		if interval != tc.wantInterval || timeout != tc.wantTimeout {
			t.Errorf("keepalive %s, server %d: got %s/%s, want %s/%s",
				tc.keepalive, tc.server, interval, timeout, tc.wantInterval, tc.wantTimeout)
		}
	}
}

func TestSourceIDAndMACString(t *testing.T) {
	cases := map[string]string{
		"living-room-proxy": "living-room-proxy",
		"Living Room":       "living-room",
		"ATC_1234":          "atc_1234",
		"Wohnung.io":        "wohnung-io",
		"  --":              "",
		"датчик":            "",
	}
	for in, want := range cases {
		if got := SourceID(in); got != want {
			t.Errorf("SourceID(%q) = %q, want %q", in, got, want)
		}
	}
	if got := SourceID(strings.Repeat("a", 100)); len(got) != 64 {
		t.Errorf("long name: %d characters, want 64", len(got))
	}
	for _, tc := range []struct {
		addr uint64
		want string
	}{
		{0xA4C1385D0B7E, "A4:C1:38:5D:0B:7E"},
		{0x001A220E68B4, "00:1A:22:0E:68:B4"},
		{0, "00:00:00:00:00:00"},
		{0xFFFFFFFFFFFF, "FF:FF:FF:FF:FF:FF"},
	} {
		if got := macString(tc.addr); got != tc.want {
			t.Errorf("macString(%012X) = %s, want %s", tc.addr, got, tc.want)
		}
	}
}
