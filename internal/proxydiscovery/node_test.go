package proxydiscovery

import (
	"net"
	"testing"
)

func TestParseEntry(t *testing.T) {
	// The answer of an XZG board with its Bluetooth proxy, as resolved on
	// the test network.
	e := Entry{
		Name: "xzg-210f._esphomelib._tcp.local.",
		Host: "XZG-210F.local.",
		IPv4: net.ParseIP("10.0.0.88"),
		Port: 6053,
		TXT: []string{"network=ethernet", "board=esp32dev", "platform=ESP32", "mac=08d1f92d210f",
			"version=2026.5.1", "friendly_name=XZG-210F"},
	}
	n, ok := ParseEntry(e)
	want := Node{Name: "xzg-210f", Host: "XZG-210F.local", Addr: "10.0.0.88", Port: 6053,
		FriendlyName: "XZG-210F", MAC: "08d1f92d210f", Version: "2026.5.1", Platform: "ESP32", Board: "esp32dev"}
	if !ok || n != want {
		t.Fatalf("ParseEntry = %+v, %v\nwant %+v", n, ok, want)
	}
	if n.Key() != "08d1f92d210f" {
		t.Errorf("Key = %q", n.Key())
	}
}

func TestParseEntryEncryptionAndEscapes(t *testing.T) {
	n, ok := ParseEntry(Entry{
		Name: `living\032room\.proxy._ESPHomeLib._TCP.local.`,
		IPv4: net.IPv4(10, 0, 0, 5),
		Port: 6053,
		TXT:  []string{"api_encryption=Noise_NNpsk0_25519_ChaChaPoly_SHA256", "MAC=AA:BB:CC:DD:EE:FF", "junk"},
	})
	if !ok || n.Name != "living room.proxy" || !n.Encrypted || n.MAC != "aabbccddeeff" {
		t.Fatalf("got %+v, %v", n, ok)
	}
	// api_encryption_supported only says the device could use a key.
	n, _ = ParseEntry(Entry{Name: "a._esphomelib._tcp.local.", IPv4: net.IPv4(10, 0, 0, 6), Port: 6053,
		TXT: []string{"api_encryption_supported=Noise_NNpsk0_25519_ChaChaPoly_SHA256"}})
	if n.Encrypted {
		t.Error("api_encryption_supported taken as encryption")
	}
	if n.Key() != "a" {
		t.Errorf("Key without MAC = %q", n.Key())
	}
}

func TestParseEntryRejects(t *testing.T) {
	for name, e := range map[string]Entry{
		"other service": {Name: "printer._ipp._tcp.local.", IPv4: net.IPv4(10, 0, 0, 1), Port: 631},
		"no address":    {Name: "a._esphomelib._tcp.local.", Port: 6053},
		"IPv6 only":     {Name: "a._esphomelib._tcp.local.", IPv4: net.ParseIP("fe80::1"), Port: 6053},
		"no port":       {Name: "a._esphomelib._tcp.local.", IPv4: net.IPv4(10, 0, 0, 1)},
		"empty name":    {Name: "._esphomelib._tcp.local.", IPv4: net.IPv4(10, 0, 0, 1), Port: 6053},
	} {
		if n, ok := ParseEntry(e); ok {
			t.Errorf("%s: accepted as %+v", name, n)
		}
	}
}

func TestNormalizeMAC(t *testing.T) {
	for in, want := range map[string]string{
		"08:D1:F9:2D:21:0F": "08d1f92d210f",
		"08-d1-f9-2d-21-0f": "08d1f92d210f",
		"08d1.f92d.210f":    "08d1f92d210f",
		"08d1f92d210":       "",
		"zzd1f92d210f":      "",
	} {
		if got := NormalizeMAC(in); got != want {
			t.Errorf("NormalizeMAC(%q) = %q, want %q", in, got, want)
		}
	}
}
