package esphome

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

// testKey is the key of the encrypted fake proxies; otherKey does not match
// it. encoded returns a key in the form the configuration holds it.
var (
	testKey  = bytes.Repeat([]byte{0x42}, 32)
	otherKey = bytes.Repeat([]byte{0x24}, 32)
)

func encoded(key []byte) string { return base64.StdEncoding.EncodeToString(key) }

// assertKeyNotLogged fails when the log holds the key in any form.
func assertKeyNotLogged(t *testing.T, logs *syncBuffer, key []byte) {
	t.Helper()
	for _, form := range []string{encoded(key), fmt.Sprintf("%x", key), fmt.Sprintf("% x", key), string(key)} {
		if strings.Contains(logs.String(), form) {
			t.Errorf("log holds the key (as %q); log:\n%s", form, strings.TrimSpace(logs.String()))
		}
	}
}

// The whole path over an encrypted connection: every session starts with
// the Noise handshake, and the messages are the plaintext ones.
func TestSourceEncryptedProxy(t *testing.T) {
	p := newFakeProxy(t, &fakeProxy{name: "Living-Room Proxy", key: testKey, deviceName: "living-room-proxy", deviceMAC: "AA:BB:CC:DD:EE:FF"})
	p.afterSub = []func(*fakeConn){
		func(c *fakeConn) {
			// One batch, an answered ping, then the device reboots.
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

	src, logs := newTestSource(t, p, types.ESPHomeSourceConfig{Key: encoded(testKey)})
	mustStart(t, src, context.Background())

	ads := collect(t, src.Advertisements(), 2)
	if a := ads[0]; a.Addr != "A4:C1:38:5D:0B:7E" || a.RSSI != -67 || a.AddrType != types.AddrRandom || !bytes.Equal(a.Raw, adRandom.Data) {
		t.Errorf("first advertisement: %+v", a)
	}
	if b := ads[1]; b.Addr != "00:1A:22:0E:68:B4" || b.RSSI != -12 || len(b.Raw) != 3 {
		t.Errorf("second advertisement: %+v", b)
	}

	p.waitFor(t, "the second session", func() bool { return p.sessionCount() >= 2 })
	want := []int{msgHelloRequest, msgDeviceInfoRequest, msgBluetoothScannerSetMode, msgSubscribeBluetoothLEAdvertisements, msgPingResponse}
	if got := p.types(0); !equal(got, want) {
		t.Errorf("session 0 messages = %v, want %v", got, want)
	}
	if got := p.types(1); len(got) < 4 || !equal(got[:4], want[:4]) {
		t.Errorf("session 1 starts with %v, want %v", got, want[:4])
	}

	// The connection log names the transport; the key appears nowhere.
	if n := countLog(logs, "Connected to ESPHome Bluetooth proxy"); n != 2 {
		t.Errorf("%d connected log lines, want 2", n)
	}
	if n := countLog(logs, "\"transport\":\"noise\""); n != 2 {
		t.Errorf("%d log lines name the noise transport, want 2; log:\n%s", n, strings.TrimSpace(logs.String()))
	}
	if strings.Contains(logs.String(), "\"transport\":\"plaintext\"") {
		t.Errorf("a session was logged as plaintext; log:\n%s", strings.TrimSpace(logs.String()))
	}
	assertKeyNotLogged(t, logs, testKey)
}

// A source without a key connects in plaintext, and its log says so.
func TestSourcePlaintextTransportLogged(t *testing.T) {
	p := newFakeProxy(t, &fakeProxy{name: "proxy"})
	p.afterSub = []func(*fakeConn){func(c *fakeConn) { _ = c.sendAdverts(adPublic) }}
	src, logs := newTestSource(t, p, types.ESPHomeSourceConfig{})
	mustStart(t, src, context.Background())
	collect(t, src.Advertisements(), 1)
	assertLog(t, logs, "Connected to ESPHome Bluetooth proxy", "\"transport\":\"plaintext\"")
}

// The error that ends a session says why the key did not work: it names
// the reason the device gives, and never the key.
func TestSourceKeyErrorsSayWhy(t *testing.T) {
	cases := map[string]struct {
		proxy *fakeProxy
		cfg   types.ESPHomeSourceConfig
		texts []string // in one error log line
	}{
		"encrypted proxy, no key": {&fakeProxy{name: "proxy", key: testKey}, types.ESPHomeSourceConfig{},
			[]string{"requires encryption", "Bad indicator byte"}},
		"encrypted proxy, wrong key": {&fakeProxy{name: "proxy", key: testKey}, types.ESPHomeSourceConfig{Key: encoded(otherKey)},
			[]string{"invalid encryption key", "rejected the handshake"}},
		"plaintext proxy, key set": {&fakeProxy{name: "proxy"}, types.ESPHomeSourceConfig{Key: encoded(testKey)},
			[]string{"no encryption enabled", "dropped the encrypted hello"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p := newFakeProxy(t, tc.proxy)
			src, logs := newTestSource(t, p, tc.cfg)
			mustStart(t, src, context.Background())
			p.waitFor(t, "a retry", func() bool { return p.sessionCount() >= 2 })
			assertLog(t, logs, append([]string{"\"level\":\"error\"", "retrying"}, tc.texts...)...)
			assertKeyNotLogged(t, logs, testKey)
			assertKeyNotLogged(t, logs, otherKey)
		})
	}
}

// A key that is not a 32-byte value in base64 is refused before connecting,
// and the error does not repeat it.
func TestNewRejectsBadKey(t *testing.T) {
	for _, key := range []string{
		"not base64!",
		encoded(testKey[:16]),
		encoded(append(bytes.Clone(testKey), 0)),
		encoded(otherKey)[:43] + "*", // one character changed: not base64
	} {
		cfg := types.ESPHomeSourceConfig{Host: "proxy.lan", Key: key}
		if _, err := New(&cfg, zerolog.Nop()); err == nil {
			t.Errorf("key %q accepted", key)
		} else if strings.Contains(err.Error(), key) {
			t.Errorf("error quotes the key: %v", err)
		}
	}

	// The key is accepted with and without its padding and around
	// whitespace, as when it is copied from a device configuration.
	for _, key := range []string{
		encoded(testKey),
		encoded(testKey)[:43], // without the padding
		"\t" + encoded(testKey) + "\n",
	} {
		cfg := types.ESPHomeSourceConfig{Host: "proxy.lan", Key: key}
		src, err := New(&cfg, zerolog.Nop())
		if err != nil {
			t.Errorf("key %q: %v", key, err)
		} else if !bytes.Equal(src.key, testKey) {
			t.Errorf("key %q decoded to other bytes", key)
		}
	}
}
