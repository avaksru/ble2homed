package mqtt

import (
	"net"
	"path/filepath"
	"testing"

	"github.com/avaksru/ble2homed/internal/parser"
	"github.com/avaksru/ble2homed/internal/source"
	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

func TestITAGDiscoveryWithDuplicatePayload(t *testing.T) {
	publisher := &Publisher{
		config: &types.Config{
			DatabasePath: filepath.Join(t.TempDir(), "devices.json"),
			KnownDevices: map[string]types.KnownDevice{},
		},
		logger: zerolog.Nop(), permitJoin: true,
	}
	merger := source.NewMerger(source.MergerConfig{})
	adv := types.Advertisement{Addr: "aa:bb:cc:dd:ee:ff", Manufacturer: []byte{1, 2}, SourceID: "proxy"}
	if !publisher.ShouldProcessAdvertisement(adv.Addr) || !merger.Accept(&adv) {
		t.Fatal("unnamed advertisement was dropped")
	}
	adv.Name = "iTAG"
	if !merger.Accept(&adv) {
		t.Fatal("iTAG name was dropped as a duplicate payload")
	}
	device := types.NewDevice(adv.Addr)
	device.Name = adv.Name
	device.IsITAG = parser.IsITAGAdvertisement(adv, []string{"iTAG"})
	added, err := publisher.updateDeviceDatabase(device)
	if err != nil || !added {
		t.Fatalf("iTAG was not added: added=%v error=%v", added, err)
	}
	db, err := publisher.loadDeviceDatabase()
	if err != nil || len(db.Devices) != 1 || !db.Devices[0].ITAG {
		t.Fatalf("iTAG database entry missing: db=%+v error=%v", db, err)
	}
}

func TestUpdateDeviceDatabaseAddsBTHomeMetricsOnlyWhenPermitJoinEnabled(t *testing.T) {
	newDevice := func() *types.Device {
		device := types.NewDevice("aa:bb:cc:dd:ee:ff")
		device.SetParsedValue("co2", types.ParsedValue{
			Value:  800,
			Type:   "co2",
			Unit:   "ppm",
			Source: "BTHome v2",
		})
		device.SetParsedValue("distance", types.ParsedValue{
			Value:  12,
			Type:   "distance",
			Unit:   "mm",
			Source: "BTHome v2",
		})
		device.SetParsedValue("distance_2", types.ParsedValue{
			Value:  7.8,
			Type:   "distance",
			Unit:   "m",
			Source: "BTHome v2",
		})
		device.SetParsedValue("motion", types.ParsedValue{
			Value:  true,
			Type:   "binary",
			Source: "BTHome v2",
		})
		return device
	}

	t.Run("permit join disabled", func(t *testing.T) {
		publisher := &Publisher{
			config: &types.Config{
				DatabasePath: filepath.Join(t.TempDir(), "devices.json"),
				KnownDevices: map[string]types.KnownDevice{},
			},
			logger: zerolog.Nop(),
		}

		added, err := publisher.updateDeviceDatabase(newDevice())
		if err != nil {
			t.Fatalf("updateDeviceDatabase returned error: %v", err)
		}
		if added {
			t.Fatal("device added while permitJoin is disabled")
		}
	})

	t.Run("permit join enabled", func(t *testing.T) {
		publisher := &Publisher{
			config: &types.Config{
				DatabasePath: filepath.Join(t.TempDir(), "devices.json"),
				KnownDevices: map[string]types.KnownDevice{},
			},
			logger:     zerolog.Nop(),
			permitJoin: true,
		}

		added, err := publisher.updateDeviceDatabase(newDevice())
		if err != nil {
			t.Fatalf("updateDeviceDatabase returned error: %v", err)
		}
		if !added {
			t.Fatal("BTHome device with a parsed metric was not added")
		}

		db, err := publisher.loadDeviceDatabase()
		if err != nil {
			t.Fatalf("loadDeviceDatabase returned error: %v", err)
		}
		if len(db.Devices) != 1 {
			t.Fatalf("database contains %d devices, want 1", len(db.Devices))
		}

		hasCO2 := false
		for _, expose := range db.Devices[0].Exposes {
			if expose == "co2" {
				hasCO2 = true
				break
			}
		}
		if !hasCO2 {
			t.Fatalf("CO2 metric missing from device exposes: %v", db.Devices[0].Exposes)
		}
		if got := db.Devices[0].Options["distance_2"].Unit; got != "m" {
			t.Errorf("persisted second distance unit = %q, want m", got)
		}
		if got := db.Devices[0].Options["motion"].Type; got != "binary_sensor" {
			t.Errorf("persisted motion type = %q, want binary_sensor", got)
		}
	})
}

func TestDiscoveredSourcesPersistAndCanBeRemoved(t *testing.T) {
	databasePath := filepath.Join(t.TempDir(), "devices.json")
	config := &types.Config{
		DatabasePath: databasePath,
		Sources: []types.ESPHomeSourceConfig{
			{Host: "192.0.2.10", Port: types.ESPHomeDefaultPort, Name: "proxy-a"},
		},
		Adv2Eth: []types.Adv2EthSourceConfig{
			{Host: "192.0.2.20", Port: types.Adv2EthDefaultPort},
		},
	}
	publisher := &Publisher{config: config, logger: zerolog.Nop(), version: "test"}
	discovered := types.ESPHomeSourceConfig{
		Host: "192.0.2.30", Port: types.ESPHomeDefaultPort, Name: "proxy-b",
		Key: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
	}
	if err := publisher.AddESPHomeSource(discovered); err != nil {
		t.Fatalf("AddESPHomeSource: %v", err)
	}
	wch := types.Adv2EthSourceConfig{Host: "192.0.2.31", Name: "wch-garage"}
	if err := publisher.AddAdv2EthSource(wch); err != nil {
		t.Fatalf("AddAdv2EthSource: %v", err)
	}

	restarted := &Publisher{
		config: &types.Config{DatabasePath: databasePath},
		logger: zerolog.Nop(),
	}
	if err := restarted.RefreshSourcesFromDatabase(); err != nil {
		t.Fatalf("RefreshSourcesFromDatabase: %v", err)
	}
	if len(restarted.config.Sources) != 1 || restarted.config.Sources[0].Host != discovered.Host {
		t.Fatalf("sources after reload = %+v", restarted.config.Sources)
	}
	if len(restarted.config.Adv2Eth) != 1 || restarted.config.Adv2Eth[0].Host != wch.Host {
		t.Fatalf("WCHBLE2ETH sources after reload = %+v", restarted.config.Adv2Eth)
	}
	db, err := restarted.loadDeviceDatabase()
	if err != nil {
		t.Fatalf("loadDeviceDatabase: %v", err)
	}
	if len(db.Sources) != 2 || db.Sources[0].Key != discovered.Key || db.Sources[1].Type != types.SourceTypeAdv2Eth {
		t.Fatalf("persisted sources = %+v", db.Sources)
	}

	status := types.SourceStatus{
		ID: "proxy-b", Type: types.SourceTypeESPHome,
		Host: net.JoinHostPort(discovered.Host, "6053"),
	}
	if err := restarted.RemoveSource(status); err != nil {
		t.Fatalf("RemoveSource: %v", err)
	}
	if !restarted.IsSourceRemoved(status.Type, discovered.Host, 6053, status.ID) {
		t.Fatal("removed source is not suppressed")
	}

	afterRemoval := &Publisher{
		config: &types.Config{
			DatabasePath: databasePath,
			Sources: []types.ESPHomeSourceConfig{
				{Host: discovered.Host, Port: 6053, Name: discovered.Name},
			},
		},
		logger: zerolog.Nop(),
	}
	if err := afterRemoval.RefreshSourcesFromDatabase(); err != nil {
		t.Fatalf("RefreshSourcesFromDatabase after removal: %v", err)
	}
	if len(afterRemoval.config.Sources) != 0 {
		t.Fatalf("removed proxy restored from config/database: %+v", afterRemoval.config.Sources)
	}
}

func TestRemoveAdv2EthSourceSuppressesConfiguredEndpoint(t *testing.T) {
	databasePath := filepath.Join(t.TempDir(), "devices.json")
	cfg := types.Adv2EthSourceConfig{Host: "192.0.2.40", Port: types.Adv2EthDefaultPort}
	publisher := &Publisher{
		config: &types.Config{DatabasePath: databasePath, Adv2Eth: []types.Adv2EthSourceConfig{cfg}},
		logger: zerolog.Nop(),
	}
	status := types.SourceStatus{
		ID: "garage", Type: types.SourceTypeAdv2Eth,
		Host: net.JoinHostPort(cfg.Host, "1000"),
	}
	if err := publisher.RemoveSource(status); err != nil {
		t.Fatalf("RemoveSource: %v", err)
	}
	restarted := &Publisher{
		config: &types.Config{DatabasePath: databasePath, Adv2Eth: []types.Adv2EthSourceConfig{cfg}},
		logger: zerolog.Nop(),
	}
	if err := restarted.RefreshSourcesFromDatabase(); err != nil {
		t.Fatalf("RefreshSourcesFromDatabase: %v", err)
	}
	if len(restarted.config.Adv2Eth) != 0 {
		t.Fatalf("removed WCHBLE2ETH source restored: %+v", restarted.config.Adv2Eth)
	}
}
