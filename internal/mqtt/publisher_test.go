package mqtt

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/avaksru/ble2homed/internal/parser"
	"github.com/avaksru/ble2homed/internal/source"
	"github.com/avaksru/ble2homed/pkg/types"
	mqttlib "github.com/eclipse/paho.mqtt.golang"
	"github.com/rs/zerolog"
)

type testPublishToken struct{ mqttlib.Token }

func (testPublishToken) Wait() bool                     { return true }
func (testPublishToken) WaitTimeout(time.Duration) bool { return true }
func (testPublishToken) Error() error                   { return nil }

type testCommandClient struct {
	mqttlib.Client
	handler    mqttlib.MessageHandler
	subscribed map[string]byte
	published  map[string][]byte
	retained   map[string]bool
}

func (c *testCommandClient) IsConnected() bool { return true }
func (c *testCommandClient) SubscribeMultiple(topics map[string]byte, handler mqttlib.MessageHandler) mqttlib.Token {
	c.handler = handler
	c.subscribed = topics
	return testPublishToken{}
}
func (c *testCommandClient) Publish(topic string, _ byte, retained bool, payload interface{}) mqttlib.Token {
	c.published[topic] = append([]byte(nil), payload.([]byte)...)
	c.retained[topic] = retained
	return testPublishToken{}
}

type testCommandMessage struct {
	mqttlib.Message
	payload []byte
}

func (m testCommandMessage) Topic() string   { return "homed/command/bt" }
func (m testCommandMessage) Payload() []byte { return m.payload }

func BenchmarkPublishBleStatus(b *testing.B) {
	raw := &testCommandClient{published: make(map[string][]byte), retained: make(map[string]bool)}
	client := &Client{client: raw, connected: true, config: &MQTTConfig{}, logger: zerolog.Nop()}
	cfg := &types.Config{
		DatabasePath: filepath.Join(b.TempDir(), "devices.json"),
		MQTTPrefix:   "homed",
		KnownDevices: make(map[string]types.KnownDevice),
	}
	publisher := NewPublisher(client, cfg, zerolog.Nop(), "test")
	db := &deviceDatabase{}
	for i := 0; i < 100; i++ {
		id := fmt.Sprintf("aa:bb:cc:dd:ee:%02x", i)
		cfg.KnownDevices[id] = types.KnownDevice{Name: id}
		cfg.KnownDevicesOrder = append(cfg.KnownDevicesOrder, id)
		db.Devices = append(db.Devices, dbDevice{ID: id, Name: id, Exposes: []string{"temperature", "battery", "rssi"}})
	}
	if err := publisher.saveDeviceDatabase(db); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := publisher.publishBleStatus(false); err != nil {
			b.Fatal(err)
		}
	}
}

func TestPublishBleStatusUsesCurrentDatabase(t *testing.T) {
	raw := &testCommandClient{published: make(map[string][]byte), retained: make(map[string]bool)}
	client := &Client{client: raw, connected: true, config: &MQTTConfig{}, logger: zerolog.Nop()}
	cfg := &types.Config{
		DatabasePath:      filepath.Join(t.TempDir(), "devices.json"),
		MQTTPrefix:        "homed",
		KnownDevices:      map[string]types.KnownDevice{"aa:bb": {Name: "first"}, "cc:dd": {Name: "second"}},
		KnownDevicesOrder: []string{"cc:dd", "aa:bb"},
	}
	publisher := NewPublisher(client, cfg, zerolog.Nop(), "test")
	db := &deviceDatabase{Devices: []dbDevice{
		{ID: "AA-BB", Exposes: []string{"temperature"}},
		{ID: "aa:bb", Exposes: []string{"duplicate"}},
		{ID: "cc:dd", Exposes: []string{"battery"}},
	}}
	if err := publisher.saveDeviceDatabase(db); err != nil {
		t.Fatal(err)
	}
	check := func(want []string) {
		t.Helper()
		if _, err := publisher.publishBleStatus(true); err != nil {
			t.Fatal(err)
		}
		var status types.BleStatus
		if err := json.Unmarshal(raw.published["homed/status/bt"], &status); err != nil {
			t.Fatal(err)
		}
		var wireStatus struct {
			Devices []struct {
				ID      string `json:"id"`
				Address string `json:"address"`
			} `json:"devices"`
		}
		if err := json.Unmarshal(raw.published["homed/status/bt"], &wireStatus); err != nil {
			t.Fatal(err)
		}
		if len(wireStatus.Devices) != 2 {
			t.Fatalf("wire status devices = %+v", wireStatus.Devices)
		}
		for i, wantID := range []string{"cc:dd", "aa:bb"} {
			device := wireStatus.Devices[i]
			if device.ID != wantID || device.Address != wantID {
				t.Errorf("wire status device %d: id = %q, address = %q, want both %q", i, device.ID, device.Address, wantID)
			}
		}
		if len(status.Devices) != 2 || status.Devices[0].ID != "cc:dd" ||
			!reflect.DeepEqual(status.Devices[0].Exposes, []string{"battery"}) ||
			status.Devices[1].ID != "aa:bb" || !reflect.DeepEqual(status.Devices[1].Exposes, want) {
			t.Fatalf("status devices = %+v", status.Devices)
		}
	}
	check([]string{"temperature"})
	db.Devices[0].Exposes = []string{"humidity"}
	if err := publisher.saveDeviceDatabase(db); err != nil {
		t.Fatal(err)
	}
	check([]string{"humidity"})

	if err := os.WriteFile(cfg.DatabasePath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := publisher.publishBleStatus(true); err == nil {
		t.Fatal("invalid database was silently accepted")
	}
}

func TestManualDeviceExposesAreSavedAndPublished(t *testing.T) {
	raw := &testCommandClient{published: make(map[string][]byte), retained: make(map[string]bool)}
	client := &Client{client: raw, connected: true, config: &MQTTConfig{}, logger: zerolog.Nop()}
	cfg := &types.Config{
		DatabasePath: filepath.Join(t.TempDir(), "devices.json"),
		MQTTPrefix:   "homed",
		Publish:      types.PublishConfig{BasePrefix: "homed"},
	}
	publisher := NewPublisher(client, cfg, zerolog.Nop(), "test")
	subscriber := NewSubscriber(client, publisher, "homed", zerolog.Nop())
	if err := subscriber.SubscribeCommands(nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw.subscribed["homed/command/bt"]; !ok || len(raw.subscribed) != 1 {
		t.Fatalf("subscribed topics = %v, want only homed/command/bt", raw.subscribed)
	}

	const mac = "ff:ff:12:aa:88:ba"
	const topic = "homed/expose/bt/" + mac
	t.Cleanup(func() { lastExposeHash.Delete(mac) })
	for _, step := range []struct {
		name    string
		payload string
		want    []string
	}{
		{"add", `{"action":"updateDevice","data":{"address":"FF:FF:12:AA:88:BA","name":"tag","exposes":["switch","rssi","last"]}}`, []string{"switch", "rssi", "last"}},
		{"omitted", `{"action":"updateDevice","device":"tag","data":{"name":"tag"}}`, []string{"switch", "rssi", "last"}},
		{"invalid", `{"action":"updateDevice","device":"tag","data":{"exposes":["rssi",1]}}`, []string{"switch", "rssi", "last"}},
		{"edit", `{"action":"updateDevice","device":"tag","data":{"exposes":["rssi"]}}`, []string{"rssi"}},
		{"repeat", `{"action":"updateDevice","device":"tag","data":{"exposes":["rssi"]}}`, []string{"rssi"}},
		{"clear", `{"action":"updateDevice","device":"tag","data":{"exposes":[]}}`, []string{}},
	} {
		t.Run(step.name, func(t *testing.T) {
			raw.handler(raw, testCommandMessage{payload: []byte(step.payload)})
			db, err := publisher.loadDeviceDatabase()
			if err != nil || len(db.Devices) != 1 {
				t.Fatalf("database = %+v, error = %v", db, err)
			}
			if !reflect.DeepEqual(db.Devices[0].Exposes, step.want) {
				t.Fatalf("stored exposes = %v, want %v", db.Devices[0].Exposes, step.want)
			}
			var expose types.HomedExpose
			if err := json.Unmarshal(raw.published[topic], &expose); err != nil {
				t.Fatalf("expose payload %q: %v", raw.published[topic], err)
			}
			if !raw.retained[topic] || !reflect.DeepEqual(expose.Common.Items, step.want) {
				t.Fatalf("published exposes = %v, retained = %v; want %v retained", expose.Common.Items, raw.retained[topic], step.want)
			}
		})
	}
}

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
	if err := restarted.AddESPHomeSource(types.ESPHomeSourceConfig{
		Host: discovered.Host, Port: 6053, Name: "proxy-renamed",
	}); err != nil {
		t.Fatalf("re-add updated ESPHome source: %v", err)
	}
	if restarted.IsSourceRemoved(status.Type, discovered.Host, 6053, status.ID) {
		t.Fatal("updated ESPHome source remains suppressed by its previous ID")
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
	if err := publisher.AddAdv2EthSource(types.Adv2EthSourceConfig{
		Host: cfg.Host, Port: cfg.Port, Name: "garage-renamed",
	}); err != nil {
		t.Fatalf("re-add updated WCHBLE2ETH source: %v", err)
	}
	if publisher.IsSourceRemoved(status.Type, cfg.Host, cfg.Port, status.ID) {
		t.Fatal("updated WCHBLE2ETH source remains suppressed by its previous ID")
	}
}
