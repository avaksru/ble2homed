package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/avaksru/ble2homed/internal/adv2eth"
	"github.com/avaksru/ble2homed/internal/ble"
	"github.com/avaksru/ble2homed/internal/esphome"
	"github.com/avaksru/ble2homed/internal/mqtt"
	"github.com/avaksru/ble2homed/internal/source"
	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// fakeLocal stands in for the local adapter.
type fakeLocal struct{ ch chan types.Advertisement }

func (f *fakeLocal) ID() string                                 { return "local" }
func (f *fakeLocal) Start(context.Context) error                { return nil }
func (f *fakeLocal) Stop()                                      {}
func (f *fakeLocal) Advertisements() <-chan types.Advertisement { return f.ch }

// localFactory counts how often the adapter is opened and fails when err is set.
type localFactory struct {
	calls int
	err   error
}

func (l *localFactory) open(*types.BLEConfig) (source.Source, error) {
	l.calls++
	if l.err != nil {
		return nil, l.err
	}
	return &fakeLocal{ch: make(chan types.Advertisement)}, nil
}

func proxies(hosts ...string) []types.ESPHomeSourceConfig {
	var out []types.ESPHomeSourceConfig
	for _, h := range hosts {
		out = append(out, types.ESPHomeSourceConfig{Host: h})
	}
	return out
}

func kinds(t *testing.T, sources []source.Source) (local, esp, tcp int) {
	t.Helper()
	for _, s := range sources {
		switch s.(type) {
		case *fakeLocal:
			local++
		case *esphome.ESPHomeSource:
			esp++
		case *adv2eth.Source:
			tcp++
		default:
			t.Errorf("unexpected source %T", s)
		}
	}
	return local, esp, tcp
}

func TestMakeSourcesLocalAndProxies(t *testing.T) {
	var f localFactory
	cfg := &types.Config{Sources: proxies("192.0.2.1", "192.0.2.2")}
	got, err := makeSources(cfg, f.open)
	if err != nil {
		t.Fatal(err)
	}
	if l, e, a := kinds(t, got); l != 1 || e != 2 || a != 0 || f.calls != 1 {
		t.Errorf("local=%d esphome=%d adv2eth=%d opens=%d, want 1, 2, 0, 1", l, e, a, f.calls)
	}
}

func TestMakeSourcesDisabledLocalAdapterRemainsVisible(t *testing.T) {
	off := false
	f := localFactory{}
	cfg := &types.Config{BLE: types.BLEConfig{Enabled: &off}, Sources: proxies("192.0.2.1", "192.0.2.2")}
	got, err := makeSources(cfg, f.open)
	if err != nil {
		t.Fatal(err)
	}
	if l, e, a := kinds(t, got); l != 1 || e != 2 || a != 0 || f.calls != 1 {
		t.Errorf("local=%d esphome=%d adv2eth=%d opens=%d, want 1, 2, 0, 1", l, e, a, f.calls)
	}
}

func TestMakeSourcesMissingAdapterFallsBackToProxies(t *testing.T) {
	f := localFactory{err: errors.New("no adapter")}
	cfg := &types.Config{Sources: proxies("192.0.2.1")}
	got, err := makeSources(cfg, f.open)
	if err != nil {
		t.Fatal(err)
	}
	if l, e, a := kinds(t, got); l != 0 || e != 1 || a != 0 {
		t.Errorf("local=%d esphome=%d adv2eth=%d, want 0, 1, 0", l, e, a)
	}
}

func TestMakeSourcesAdv2EthOnly(t *testing.T) {
	off := false
	cfg := &types.Config{
		BLE:     types.BLEConfig{Enabled: &off},
		Adv2Eth: []types.Adv2EthSourceConfig{{Host: "192.168.1.50"}},
	}
	got, err := makeSources(cfg, (&localFactory{}).open)
	if err != nil {
		t.Fatal(err)
	}
	if l, e, a := kinds(t, got); l != 1 || e != 0 || a != 1 {
		t.Errorf("local=%d esphome=%d adv2eth=%d, want 1, 0, 1", l, e, a)
	}
}

func TestMakeSourcesErrors(t *testing.T) {
	off := false
	f := localFactory{err: errors.New("no adapter")}
	if got, err := makeSources(&types.Config{}, f.open); err != nil || len(got) != 0 {
		t.Errorf("missing local adapter should allow startup without sources: %v, %v", got, err)
	}
	if got, err := makeSources(&types.Config{BLE: types.BLEConfig{Enabled: &off}}, f.open); err != nil || len(got) != 0 {
		t.Errorf("disabled local adapter should allow startup without an adapter: %v, %v", got, err)
	}
	if got, err := makeSources(&types.Config{BLE: types.BLEConfig{Enabled: &off}}, (&localFactory{}).open); err != nil || len(got) != 1 {
		t.Errorf("disabled local adapter should remain available in the source list: %v, %v", got, err)
	}
	if _, err := makeSources(&types.Config{Sources: []types.ESPHomeSourceConfig{{Host: "x", Key: "short"}}}, (&localFactory{}).open); err == nil {
		t.Error("an invalid key must fail")
	}
	if _, err := makeSources(&types.Config{Adv2Eth: []types.Adv2EthSourceConfig{{Host: ""}}}, (&localFactory{}).open); err == nil {
		t.Error("an invalid WCHBLE2ETH source must fail")
	}
}

// With mDNS discovery on, an empty start is fine: the proxies come later.
func TestMakeSourcesDiscoveryOnly(t *testing.T) {
	off := false
	disc := types.DiscoveryConfig{MDNS: true}
	got, err := makeSources(&types.Config{BLE: types.BLEConfig{Enabled: &off}, Discovery: disc}, (&localFactory{}).open)
	if err != nil || len(got) != 1 {
		t.Fatalf("discovery with disabled local adapter: %v, %v", got, err)
	}
	f := localFactory{err: errors.New("no adapter")}
	if _, err := makeSources(&types.Config{Discovery: disc}, f.open); err != nil {
		t.Errorf("missing adapter with discovery: %v", err)
	}
}

func TestBLECommandHandlerAddsProxyConfigurations(t *testing.T) {
	var gotESPHome types.ESPHomeSourceConfig
	var gotAdv2Eth types.Adv2EthSourceConfig
	handler := &BLECommandHandler{
		addSource: func(esp types.ESPHomeSourceConfig, adv types.Adv2EthSourceConfig) error {
			gotESPHome, gotAdv2Eth = esp, adv
			return nil
		},
	}

	err := handler.AddSource(map[string]interface{}{
		"type": "esphome", "host": "proxy.lan", "port": float64(6053),
		"name": "living room", "keepalive": float64(30), "passive_scan": true,
		"key": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
	})
	if err != nil {
		t.Fatalf("AddSource ESPHome: %v", err)
	}
	if gotESPHome.Host != "proxy.lan" || gotESPHome.Name != "living room" ||
		gotESPHome.Port != 6053 || gotESPHome.Keepalive != 30 || !gotESPHome.PassiveScan ||
		gotESPHome.Key == "" {
		t.Fatalf("ESPHome config = %+v", gotESPHome)
	}

	err = handler.AddSource(map[string]interface{}{
		"type": "adv2eth", "host": "192.0.2.50", "name": "garage",
	})
	if err != nil {
		t.Fatalf("AddSource WCHBLE2ETH: %v", err)
	}
	if gotAdv2Eth.Host != "192.0.2.50" || gotAdv2Eth.Name != "garage" || gotAdv2Eth.Port != types.Adv2EthDefaultPort {
		t.Fatalf("WCHBLE2ETH config = %+v", gotAdv2Eth)
	}
}

func TestBLECommandHandlerUpdatesProxyConfiguration(t *testing.T) {
	var gotID string
	var gotESPHome types.ESPHomeSourceConfig
	var gotAdv2Eth types.Adv2EthSourceConfig
	handler := &BLECommandHandler{
		updateSource: func(id string, esp types.ESPHomeSourceConfig, adv types.Adv2EthSourceConfig) error {
			gotID, gotESPHome, gotAdv2Eth = id, esp, adv
			return nil
		},
	}

	err := handler.UpdateSource("old-proxy", map[string]interface{}{
		"type": "adv2eth", "host": "proxy.lan", "port": float64(1001), "name": "garage",
	})
	if err != nil {
		t.Fatalf("UpdateSource: %v", err)
	}
	if gotID != "old-proxy" || gotESPHome.Host != "" ||
		gotAdv2Eth.Host != "proxy.lan" || gotAdv2Eth.Port != 1001 || gotAdv2Eth.Name != "garage" {
		t.Fatalf("update arguments = %q, %+v, %+v", gotID, gotESPHome, gotAdv2Eth)
	}
	if err := handler.UpdateSource("", map[string]interface{}{"type": "adv2eth", "host": "proxy.lan"}); err == nil {
		t.Fatal("UpdateSource accepted an empty source identifier")
	}
}

func TestSetupLoggerCreatesConfiguredFile(t *testing.T) {
	oldLogger := log.Logger
	oldLevel := zerolog.GlobalLevel()
	oldTimeFormat := zerolog.TimeFieldFormat
	path := filepath.Join(t.TempDir(), "logs", "ble2homed.log")
	t.Cleanup(func() {
		if err := closeLogFile(); err != nil {
			t.Errorf("close log file: %v", err)
		}
		log.Logger = oldLogger
		zerolog.SetGlobalLevel(oldLevel)
		zerolog.TimeFieldFormat = oldTimeFormat
	})

	if err := setupLogger(types.LogConfig{Level: "info", FilePath: path}); err != nil {
		t.Fatalf("setupLogger: %v", err)
	}
	log.Info().Msg("configured log file test")
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	if !strings.Contains(string(content), "configured log file test") {
		t.Fatalf("log file missing test entry: %q", content)
	}
}

func TestSetupLoggerUsesDefaultPathAndReportsFileErrors(t *testing.T) {
	if got := logFilePath(types.LogConfig{}); got != types.DefaultLogFilePath {
		t.Fatalf("default log path = %q, want %q", got, types.DefaultLogFilePath)
	}

	if err := setupLogger(types.LogConfig{FilePath: t.TempDir()}); err == nil {
		t.Fatal("setupLogger succeeded when the log path is a directory")
	}
}

func TestHandleBLEConfigDoesNotRewriteStartupConfigFile(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "homed-ble.conf")
	original := []byte("{\"startup_config\":\"keep unchanged\"}\n")
	if err := os.WriteFile(configPath, original, 0o644); err != nil {
		t.Fatal(err)
	}

	enabled := false
	cfg := &types.Config{
		ConfigFilePath: configPath,
		DatabasePath:   filepath.Join(t.TempDir(), "database.json"),
		BLE:            types.BLEConfig{Enabled: &enabled},
	}
	local, err := ble.NewLocalSource(&cfg.BLE, zerolog.Nop())
	if err != nil {
		t.Fatalf("NewLocalSource: %v", err)
	}
	defer local.Stop()
	publisher := mqtt.NewPublisher(
		mqtt.NewClient(&mqtt.MQTTConfig{}, zerolog.Nop()),
		cfg,
		zerolog.Nop(),
		"test",
	)
	handler := &BLECommandHandler{publisher: publisher, config: cfg, local: local}
	if err := handler.HandleBLEConfig(map[string]interface{}{
		"name": "Kitchen adapter", "scan_interval": float64(12),
	}); err != nil {
		t.Fatalf("HandleBLEConfig: %v", err)
	}

	content, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read startup config: %v", err)
	}
	if string(content) != string(original) {
		t.Fatalf("startup config changed: %q", content)
	}
	if cfg.BLE.Name != "Kitchen adapter" {
		t.Fatalf("runtime adapter name = %q", cfg.BLE.Name)
	}
}
