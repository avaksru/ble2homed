package main

import (
	"context"
	"errors"
	"testing"

	"github.com/avaksru/ble2homed/internal/adv2eth"
	"github.com/avaksru/ble2homed/internal/esphome"
	"github.com/avaksru/ble2homed/internal/source"
	"github.com/avaksru/ble2homed/pkg/types"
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
