package config

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
)

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "homed-bt.conf")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDefaultConfigStoragePaths(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.DatabasePath != "/opt/homed-bt/database.json" {
		t.Errorf("database path = %q", cfg.DatabasePath)
	}
	if cfg.Log.FilePath != types.DefaultLogFilePath {
		t.Errorf("log file path = %q, want %q", cfg.Log.FilePath, types.DefaultLogFilePath)
	}
}

func TestLoadConfigSources(t *testing.T) {
	path := writeTemp(t, `{"ble": {"adapter": "hci1"},
"sources": [
  {"host": "192.168.1.50"},
  {"name": "Kitchen Hub", "host": "proxy.lan", "port": 6053, "keepalive": 30, "passive_scan": true, "key": "AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA="},
  {"host": "10.0.0.8", "port": 6100}
]}
`)
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BLE.Adapter != "hci1" {
		t.Errorf("adapter = %q", cfg.BLE.Adapter)
	}
	want := []types.ESPHomeSourceConfig{
		{Host: "192.168.1.50", Port: 6053, Keepalive: 20},
		{Host: "proxy.lan", Port: 6053, Name: "Kitchen Hub", Keepalive: 30, PassiveScan: true, Key: "AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA="},
		{Host: "10.0.0.8", Port: 6100, Keepalive: 20},
	}
	if len(cfg.Sources) != len(want) {
		t.Fatalf("sources = %+v", cfg.Sources)
	}
	for i := range want {
		if cfg.Sources[i] != want[i] {
			t.Errorf("sources[%d] = %+v, want %+v", i, cfg.Sources[i], want[i])
		}
		if cfg.Sources[i].PingInterval() != time.Duration(want[i].Keepalive)*time.Second {
			t.Errorf("sources[%d]: keepalive = %s", i, cfg.Sources[i].PingInterval())
		}
	}
}

func TestLoadConfigBTKeyAndLegacyAlias(t *testing.T) {
	tests := []struct {
		name        string
		config      string
		wantAdapter string
		wantEnabled bool
	}{
		{
			name:        "new JSON key takes precedence",
			config:      `{"bt":{"adapter":"hci2","enabled":false},"ble":{"adapter":"hci1","enabled":true}}`,
			wantAdapter: "hci2",
			wantEnabled: false,
		},
		{
			name:        "legacy JSON key",
			config:      `{"ble":{"adapter":"hci1","enabled":false}}`,
			wantAdapter: "hci1",
			wantEnabled: false,
		},
		{
			name:        "new YAML key",
			config:      "bt:\n  adapter: hci3\n  enabled: false\n",
			wantAdapter: "hci3",
			wantEnabled: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := LoadConfig(writeTemp(t, tt.config))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.BLE.Adapter != tt.wantAdapter || cfg.LocalAdapterEnabled() != tt.wantEnabled {
				t.Fatalf("BT config = %+v, enabled = %v", cfg.BLE, cfg.LocalAdapterEnabled())
			}
		})
	}
}

func TestLoadConfigAdv2EthSources(t *testing.T) {
	path := writeTemp(t, `{"ble": {"enabled": false}, "adv2eth": [
  {"host": " 192.168.1.50 "},
  {"name": "Kitchen BLE", "host": "adv2eth.lan", "port": 1001}
]}`)
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []types.Adv2EthSourceConfig{
		{Host: "192.168.1.50", Port: types.Adv2EthDefaultPort},
		{Host: "adv2eth.lan", Port: 1001, Name: "Kitchen BLE"},
	}
	if len(cfg.Adv2Eth) != len(want) {
		t.Fatalf("adv2eth sources = %+v", cfg.Adv2Eth)
	}
	for i := range want {
		if cfg.Adv2Eth[i] != want[i] {
			t.Errorf("adv2eth[%d] = %+v, want %+v", i, cfg.Adv2Eth[i], want[i])
		}
	}
	if cfg.LocalAdapterEnabled() {
		t.Error("ble.enabled=false did not disable the local adapter")
	}

	cfgPath := filepath.Join(t.TempDir(), "homed-bt.conf")
	if err := SaveConfig(cfg, cfgPath); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Adv2Eth) != len(want) || loaded.Adv2Eth[1] != want[1] {
		t.Errorf("adv2eth sources after save/load = %+v", loaded.Adv2Eth)
	}
}

func TestLoadConfigRejectsBadAdv2EthSources(t *testing.T) {
	cases := map[string]string{
		"missing host":      `{"adv2eth": [{}]}`,
		"host with a space": `{"adv2eth": [{"host": "a b"}]}`,
		"port out of range": `{"adv2eth": [{"host": "a", "port": 70000}]}`,
		"repeated address":  `{"adv2eth": [{"host": "a"}, {"host": "A", "port": 1000}]}`,
		"repeated name":     `{"adv2eth": [{"name": "Kitchen", "host": "a"}, {"name": "kitchen", "host": "b"}]}`,
		"unusable name":     `{"adv2eth": [{"name": "!!!", "host": "a"}]}`,
	}
	for name, fixture := range cases {
		if _, err := LoadConfig(writeTemp(t, fixture)); err == nil {
			t.Errorf("%s: configuration accepted", name)
		}
	}
}

// The key of a source is the base64 form of 32 bytes; sources without a key
// (every configuration written before keys existed) stay valid.
func TestLoadConfigSourceKey(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	encoded := base64.StdEncoding.EncodeToString(key)

	cfg, err := LoadConfig(writeTemp(t, fmt.Sprintf(
		`{"sources": [{"host": "a", "key": "%s"}, {"host": "b"}]}`, encoded)))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := cfg.Sources[0].EncryptionKey()
	if err != nil || !bytes.Equal(decoded, key) {
		t.Errorf("key of source 0 = %x, %v", decoded, err)
	}
	if decoded, err := cfg.Sources[1].EncryptionKey(); decoded != nil || err != nil {
		t.Errorf("source without a key: %x, %v", decoded, err)
	}

	// Saving keeps the key, so that a configuration rewritten by the
	// daemon still connects.
	cfg.BLE.Enabled = nil
	path := filepath.Join(t.TempDir(), "homed-bt.conf")
	if err := SaveConfig(cfg, path); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Sources) != 2 || loaded.Sources[0].Key != encoded || loaded.Sources[1].Key != "" {
		t.Errorf("keys after a round trip: %q, %q", loaded.Sources[0].Key, loaded.Sources[1].Key)
	}
}

// A key that cannot be used is refused when the configuration is loaded, and
// the error does not repeat it.
func TestLoadConfigRejectsBadKey(t *testing.T) {
	cases := map[string]string{
		"not base64":        "!!!",
		"too short":         base64.StdEncoding.EncodeToString(make([]byte, 16)),
		"too long":          base64.StdEncoding.EncodeToString(make([]byte, 33)),
		"one bad character": "AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA*",
		"hex is not it":     hex.EncodeToString(make([]byte, 32)),
	}
	for name, key := range cases {
		fixture := fmt.Sprintf(`{"sources": [{"host": "a", "key": "%s"}]}`, key)
		_, err := LoadConfig(writeTemp(t, fixture))
		if err == nil {
			t.Errorf("%s: key accepted", name)
		} else if strings.Contains(err.Error(), key) {
			t.Errorf("%s: error quotes the key: %v", name, err)
		}
	}
}

// A configuration without the new keys behaves as before: the local adapter
// is on and there are no proxies.
func TestLoadConfigBackwardCompatible(t *testing.T) {
	path := writeTemp(t, "{\"ble\": {\"adapter\": \"hci0\"}}")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sources) != 0 || !cfg.LocalAdapterEnabled() || cfg.BLE.Enabled != nil {
		t.Errorf("sources = %+v, local adapter enabled = %v, ble.enabled = %v",
			cfg.Sources, cfg.LocalAdapterEnabled(), cfg.BLE.Enabled)
	}
	path = writeTemp(t, "{\"ble\": {\"enabled\": false}, \"sources\": [{\"host\": \"192.168.1.50\"}]}")
	cfg, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LocalAdapterEnabled() || cfg.BLE.Enabled == nil || *cfg.BLE.Enabled {
		t.Errorf("ble.enabled false was not applied: %+v", cfg.BLE.Enabled)
	}
}

func TestLoadConfigRejectsBadSources(t *testing.T) {
	cases := map[string]string{
		"missing host":       "{\"sources\": [{}]}",
		"host with a space":  "{\"sources\": [{\"host\": \"a b\"}]}",
		"port out of range":  "{\"sources\": [{\"host\": \"a\", \"port\": 70000}]}",
		"keepalive too low":  "{\"sources\": [{\"host\": \"a\", \"keepalive\": 4}]}",
		"keepalive too high": "{\"sources\": [{\"host\": \"a\", \"keepalive\": 4000}]}",
		"repeated address":   "{\"sources\": [{\"host\": \"a\"}, {\"host\": \"A\", \"port\": 6053}]}",
		"repeated name":      "{\"sources\": [{\"name\": \"Kitchen\", \"host\": \"a\"}, {\"name\": \"kitchen\", \"host\": \"b\"}]}",
		"unusable name":      "{\"sources\": [{\"name\": \"!!!\", \"host\": \"a\"}]}",
	}
	for name, fixture := range cases {
		if _, err := LoadConfig(writeTemp(t, fixture)); err == nil {
			t.Errorf("%s: configuration accepted", name)
		}
	}
}

// Saving round-trips the sources and the local adapter switch.
func TestSaveConfigSources(t *testing.T) {
	off := false
	path := filepath.Join(t.TempDir(), "homed-bt.conf")
	cfg := DefaultConfig()
	cfg.Sources = []types.ESPHomeSourceConfig{{Host: "192.168.1.50", Port: 6053, Keepalive: 20}}
	cfg.BLE.Enabled = &off
	if err := SaveConfig(cfg, path); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Sources) != 1 || loaded.Sources[0].Host != "192.168.1.50" || loaded.LocalAdapterEnabled() {
		t.Errorf("sources = %+v, local adapter enabled = %v", loaded.Sources, loaded.LocalAdapterEnabled())
	}
}
