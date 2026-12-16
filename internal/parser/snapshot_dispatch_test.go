package parser

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/avaksru/ble2homed/pkg/types"
)

// Снимки диспетчера ParseBLEDataWithBindKey: какие источники данных
// (manufacturer data, service data, Eddystone, iBeacon) и как складываются
// в общий результат. UUID service data — в форме сканера (advUUID).

func TestSnapshotDispatchHomeAssistantJSON(t *testing.T) {
	ha := from("HomeAssistant")
	cfg := types.BLEConfig{}
	cases := []struct {
		name string
		json string
		cfg  types.BLEConfig
		want map[string]snapVal
	}{
		{
			name: "all keys", // synthetic vector
			json: `{"t":22.4,"h":54,"b":87,"p":1013.2,"l":350}`,
			cfg:  cfg,
			want: map[string]snapVal{
				"temp":        ha(22.4, "°C", "temp"),
				"humidity":    ha(float64(54), "%", "humidity"),
				"battery":     ha(87, "%", "battery"),
				"pressure":    ha(1013.2, "hPa", "pressure"),
				"illuminance": ha(float64(350), "lx", "illuminance"),
			},
		},
		{
			name: "json5 unquoted keys single quotes spaces", // synthetic vector
			json: `{ temp: 12.5, hum: '40' }`,
			cfg:  cfg,
			want: map[string]snapVal{
				"temp":     ha(12.5, "°C", "temp"),
				"humidity": ha(float64(40), "%", "humidity"),
			},
		},
		{
			name: "long key names", // synthetic vector
			json: `{"temperature":1,"humidity":2,"battery":3,"pressure":4,"illuminance":5}`,
			cfg:  cfg,
			want: map[string]snapVal{
				"temp":        ha(1.0, "°C", "temp"),
				"humidity":    ha(2.0, "%", "humidity"),
				"battery":     ha(3, "%", "battery"),
				"pressure":    ha(4.0, "hPa", "pressure"),
				"illuminance": ha(5.0, "lx", "illuminance"),
			},
		},
		{
			name: "aliases and case insensitive keys", // synthetic vector
			json: `{"T":5,"H":6,"PREs":7,"lux":8,"bat":9}`,
			cfg:  cfg,
			want: map[string]snapVal{
				"temp":        ha(5.0, "°C", "temp"),
				"humidity":    ha(6.0, "%", "humidity"),
				"pressure":    ha(7.0, "hPa", "pressure"),
				"illuminance": ha(8.0, "lx", "illuminance"),
				"battery":     ha(9, "%", "battery"),
			},
		},
		{
			// NOTE: current behaviour: battery приводится к int отбрасыванием дробной части.
			name: "battery is int", // synthetic vector
			json: `{"b":98.7,"t":1}`,
			cfg:  cfg,
			want: map[string]snapVal{
				"battery": ha(98, "%", "battery"),
				"temp":    ha(1.0, "°C", "temp"),
			},
		},
		{
			name: "non numeric values", // synthetic vector
			json: `{"t":"abc","h":--}`,
			cfg:  cfg,
			want: nil,
		},
		{"unknown keys", `{"rssi":-60,"mac":"aa"}`, cfg, nil},                      // synthetic vector
		{"not json", "hello:world", cfg, nil},                                      // synthetic vector
		{"empty object", "{}", cfg, nil},                                           // synthetic vector
		{"disabled", `{"t":22.4}`, types.BLEConfig{DisableJSONParsing: true}, nil}, // synthetic vector
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			adv := mfrAdv("90 05 " + hex.EncodeToString([]byte(c.json)))
			want := withRaw(c.want, compact("90 05 "+hex.EncodeToString([]byte(c.json))))
			assertSnapshot(t, ParseBLEDataWithBindKey(adv, &c.cfg, nil), want)
		})
	}
}

func TestSnapshotDispatchGATTServiceData(t *testing.T) {
	sd := from("service_data")
	gatt := from("gatt")
	cases := []struct {
		name string
		adv  types.Advertisement
		want map[string]snapVal
	}{
		{"1809 temperature", serviceAdv("1809", "e400"), one("temp", sd(22.8, "°C", "temp"))},           // synthetic vector
		{"1809 negative temperature", serviceAdv("1809", "1cfe"), one("temp", sd(-48.4, "°C", "temp"))}, // synthetic vector
		{"181A humidity", serviceAdv("181A", "b80b"), one("humidity", sd(30.0, "%", "humidity"))},       // synthetic vector
		{"180F battery", serviceAdv("180F", "5a"), one("battery", sd(90, "%", "battery"))},              // synthetic vector
		{
			name: "battery temperature humidity in one advertisement", // synthetic vector
			adv: types.Advertisement{ServiceData: []types.ServiceData{
				{UUID: advUUID("180F"), Data: mustHex(t, "5a")},
				{UUID: advUUID("1809"), Data: mustHex(t, "e400")},
				{UUID: advUUID("181A"), Data: mustHex(t, "b80b")},
			}},
			want: map[string]snapVal{
				"battery":  sd(90, "%", "battery"),
				"temp":     sd(22.8, "°C", "temp"),
				"humidity": sd(30.0, "%", "humidity"),
			},
		},
		{"2A6E temperature characteristic", shortAdv("2A6E", "e400"), one("temp", gatt(22.8, "°C", "temp"))},     // synthetic vector
		{"2A6F humidity characteristic", shortAdv("2A6F", "b80b"), one("humidity", gatt(30.0, "%", "humidity"))}, // synthetic vector
		// GATT Pressure 0x2A6D — uint32 с разрешением 0.1 Па, так что 1234 -> 123.4 Pa верно.
		{"2A6D pressure characteristic", shortAdv("2A6D", "d2040000"), one("pressure", gatt(123.4, "Pa", "pressure"))}, // synthetic vector
		// NOTE: current behaviour: характеристики GATT сравниваются с UUID целиком, а сканер
		// отдаёт 128-битную форму ("00002a6e-0000-1000-8000-00805f9b34fb", см.
		// internal/ble/scanner.go:358 и tinygo bluetooth uuid.go:155), так что эта ветка
		// для реального сканера недостижима. Насколько это важно — неопределённо:
		// UUID характеристик (2A6x) в service data рекламы обычно не встречаются.
		{"2A6E scanner 128-bit form", serviceAdv("2A6E", "e400"), nil},                                 // synthetic vector
		{"2A6F scanner 128-bit form", serviceAdv("2A6F", "b80b"), nil},                                 // synthetic vector
		{"2A6D scanner 128-bit form", serviceAdv("2A6D", "d2040000"), nil},                             // synthetic vector
		{"2a6e lowercase short form", shortAdv("2a6e", "e400"), one("temp", gatt(22.8, "°C", "temp"))}, // synthetic vector
		{"1809 one byte", serviceAdv("1809", "e4"), nil},                                               // synthetic vector
		{"1809 empty", serviceAdv("1809", ""), nil},                                                    // synthetic vector
		{"180F empty", serviceAdv("180F", ""), nil},                                                    // synthetic vector
		{"181A one byte", serviceAdv("181A", "2c"), nil},                                               // synthetic vector
		{"2A6D three bytes", serviceAdv("2A6D", "d20400"), nil},                                        // synthetic vector
		{"unknown uuid", serviceAdv("FE95", "0102"), nil},                                              // synthetic vector
		{"uuid lowercase short form", serviceAdv("1809", "e400"), one("temp", sd(22.8, "°C", "temp"))}, // synthetic vector
		// NOTE: current behaviour: UUID сравнивается через strings.Contains —
		// подойдёт любой UUID, содержащий "1809".
		{"uuid contains 1809", serviceAdv("12341809-5678-1000-8000-00805f9b34fb", "e400"), one("temp", sd(22.8, "°C", "temp"))}, // synthetic vector
		{"service data empty data", serviceAdv("1809", ""), nil},                                                                // synthetic vector
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, ParseBLEDataWithBindKey(c.adv, &types.BLEConfig{}, nil), c.want)
		})
	}
}

func TestSnapshotDispatch(t *testing.T) {
	const lywsdFrame = "50 20 aa 01 19 9c3e6a8d7cc4 0d10 04 e400 c801"
	const beaconFrame = "4C 00 02 15 " + radiusUUID + " 0001 0002 C5"
	const bthomeFrame = "40 00 2B 02 CA09"
	const eddystoneURL = "10 EE 00 62 6C 75 65 62 65 72 72 79"

	cases := []struct {
		name string
		adv  types.Advertisement
		cfg  types.BLEConfig
		want map[string]snapVal
	}{
		{"empty advertisement", types.Advertisement{}, types.BLEConfig{}, nil},                                   // synthetic vector
		{"itag name only", types.Advertisement{Name: "iTAG", Addr: "AA:BB:CC:DD:EE:FF"}, types.BLEConfig{}, nil}, // synthetic vector
		{"manufacturer one byte", mfrAdv("95"), types.BLEConfig{}, nil},                                          // synthetic vector
		// NOTE: current behaviour: ключ и значение сырых данных — hex байт company id
		// в порядке little-endian (0x1E95 -> "1e95"), а не числовой company id.
		{"manufacturer company only", mfrAdv("95 1e"), types.BLEConfig{}, mfr("951e")},                              // synthetic vector
		{"manufacturer raw", mfrAdv("95 1e 01 02 ff"), types.BLEConfig{}, mfr("951e0102ff")},                        // synthetic vector
		{"manufacturer raw disabled", mfrAdv("95 1e 01 02 ff"), types.BLEConfig{DisableManufacturerRaw: true}, nil}, // synthetic vector
		{
			name: "xiaomi fe95 with bindkey lookup", // synthetic vector
			adv: types.Advertisement{
				Addr:        "C4:7C:8D:6A:3E:9C",
				ServiceData: []types.ServiceData{{UUID: advUUID("FE95"), Data: mustHex(t, lywsdFrame)}},
			},
			cfg: types.BLEConfig{},
			want: map[string]snapVal{
				"temp":     xm(22.8, "°C", "temp"),
				"humidity": xm(45.6, "%", "humidity"),
			},
		},
		{"xiaomi fe95 short frame", serviceAdv("FE95", "50 20 aa 01"), types.BLEConfig{}, nil}, // synthetic vector
		{"bthome fcd2", serviceAdv("FCD2", bthomeFrame), types.BLEConfig{}, map[string]snapVal{
			"packet_id": bt(float64(43), "", "packet_id"),
			"temp":      bt(25.06, "°C", "temp"),
		}},
		{
			name: "ibeacon bthome eddystone and gatt in one advertisement", // synthetic vector
			adv: types.Advertisement{
				Manufacturer: mustHex(t, beaconFrame),
				ServiceData: []types.ServiceData{
					{UUID: "FEAA", Data: mustHex(t, eddystoneURL)},
					{UUID: advUUID("FCD2"), Data: mustHex(t, bthomeFrame)},
					{UUID: advUUID("180F"), Data: mustHex(t, "5a")},
				},
			},
			cfg: types.BLEConfig{},
			want: withRaw(mergeSnap(
				ibeaconWant("fda50693-a4e2-4fb1-afcf-c6eb07647825", 1, 2, -59),
				map[string]snapVal{
					"eddystone_tx_power": ed(int8(-18), "dBm", "tx_power"),
					"eddystone_url":      ed("http://www.blueberry", "", "url"),
				},
				map[string]snapVal{
					"packet_id": bt(float64(43), "", "packet_id"),
					"temp":      bt(25.06, "°C", "temp"),
				},
				one("battery", from("service_data")(90, "%", "battery")),
			), compact(beaconFrame)),
		},
		{
			name: "ibeacon bthome eddystone and gatt all disabled", // synthetic vector
			adv: types.Advertisement{
				Manufacturer: mustHex(t, beaconFrame),
				ServiceData: []types.ServiceData{
					{UUID: "FEAA", Data: mustHex(t, eddystoneURL)},
					{UUID: advUUID("FCD2"), Data: mustHex(t, bthomeFrame)},
					{UUID: advUUID("180F"), Data: mustHex(t, "5a")},
				},
			},
			cfg: types.BLEConfig{DisableIBeacon: true, DisableEddystone: true, DisableManufacturerRaw: true},
			want: withRaw(mergeSnap(
				map[string]snapVal{
					"packet_id": bt(float64(43), "", "packet_id"),
					"temp":      bt(25.06, "°C", "temp"),
				},
				one("battery", from("service_data")(90, "%", "battery")),
			), ""),
		},
		{
			// NOTE: current behaviour: при повторении ключа выигрывает более поздний источник.
			name: "two bthome service data entries last wins", // synthetic vector
			adv: types.Advertisement{ServiceData: []types.ServiceData{
				{UUID: advUUID("FCD2"), Data: mustHex(t, "40 02 CA09")},
				{UUID: advUUID("FCD2"), Data: mustHex(t, "40 02 DAFD")},
			}},
			cfg:  types.BLEConfig{},
			want: one("temp", bt(-5.5, "°C", "temp")),
		},
		{
			// NOTE: current behaviour: service data с тем же ключом перезаписывает manufacturer data.
			name: "service data overrides manufacturer values", // synthetic vector
			adv: types.Advertisement{
				Manufacturer: mustHex(t, "90 05 "+hex.EncodeToString([]byte(`{"t":22.4}`))),
				ServiceData:  []types.ServiceData{{UUID: advUUID("1809"), Data: mustHex(t, "e400")}},
			},
			cfg:  types.BLEConfig{},
			want: withRaw(one("temp", from("service_data")(22.8, "°C", "temp")), compact("90 05 "+hex.EncodeToString([]byte(`{"t":22.4}`)))),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, ParseBLEDataWithBindKey(c.adv, &c.cfg, nil), c.want)
		})
	}
}

// BindKeyLookup вызывается только для service data 0xFE95 и получает MAC устройства.
func TestSnapshotDispatchBindKeyLookup(t *testing.T) {
	const encrypted = "58 02 3b 01 2a 9c3e6a8d7cc4 0d10 06 1a952bf9a63e deadbeef"
	adv := types.Advertisement{
		Addr: "C4:7C:8D:6A:3E:9C",
		ServiceData: []types.ServiceData{
			{UUID: advUUID("FE95"), Data: mustHex(t, encrypted)},
			{UUID: advUUID("FCD2"), Data: mustHex(t, "40 02 CA09")},
		},
	}
	calls := []string{}
	got := ParseBLEDataWithBindKey(adv, &types.BLEConfig{}, func(mac string) string {
		calls = append(calls, mac)
		return "00112233445566778899aabbccddeeff"
	})
	if len(calls) != 1 || calls[0] != "C4:7C:8D:6A:3E:9C" {
		t.Errorf("lookup calls = %q, want one call with the device MAC", calls)
	}
	// NOTE: current behaviour: зашифрованный кадр не расшифровывается даже с ключом.
	assertSnapshot(t, got, one("temp", bt(25.06, "°C", "temp")))

	// Без lookup (ParseBLEData) результат тот же для незашифрованного кадра.
	plain := serviceAdv("FE95", "50 20 aa 01 19 9c3e6a8d7cc4 0d10 04 e400 c801")
	plainKey := map[string]snapVal{
		"temp":     xm(22.8, "°C", "temp"),
		"humidity": xm(45.6, "%", "humidity"),
	}
	assertSnapshot(t, ParseBLEData(plain, &types.BLEConfig{}), plainKey)
	assertSnapshot(t, ParseBLEDataWithBindKey(plain, &types.BLEConfig{}, nil), plainKey)
}

func TestSnapshotParseCommandPayload(t *testing.T) {
	cases := []struct {
		in       string
		want     []byte
		wantErr  bool
		wantNote string
	}{
		{"0102", []byte{0x01, 0x02}, false, ""},   // synthetic vector
		{"0x0102", []byte{0x01, 0x02}, false, ""}, // synthetic vector
		{"beef", []byte{0xBE, 0xEF}, false, ""},   // synthetic vector
		{" 0102 ", []byte{0x01, 0x02}, false, ""}, // synthetic vector
		{"", []byte{}, false, ""},
		{"0x", []byte{}, false, ""}, // synthetic vector
		// NOTE: current behaviour: любая строка чётной длины из hex-символов — hex,
		// поэтому "10" и "1234" — это байты 0x10 и 0x12 0x34, а не числа.
		{"10", []byte{0x10}, false, ""},         // synthetic vector
		{"1234", []byte{0x12, 0x34}, false, ""}, // synthetic vector
		// NOTE: current behaviour: префикс "0X" распознаётся как hex-префикс,
		// но при декодировании отбрасывается только "0x" — результат ошибка.
		{"0X10", nil, true, ""},                            // synthetic vector
		{"100", []byte{0x00, 0x00, 0xC8, 0x42}, false, ""}, // float32 100 LE
		{"1.5", []byte{0x00, 0x00, 0xC0, 0x3F}, false, ""}, // float32 LE
		{"-5", []byte{0x00, 0x00, 0xA0, 0xC0}, false, ""},  // synthetic vector
		{"1e3", []byte{0x00, 0x00, 0x7A, 0x44}, false, ""}, // float32 1000 LE
		{"abc", []byte("abc"), false, ""},                  // нечётная длина — не hex
		{"on", []byte("on"), false, ""},                    // synthetic vector
		{"NaN", []byte("NaN"), false, ""},                  // synthetic vector
		{"inf", []byte("inf"), false, ""},                  // synthetic vector
		{"true", []byte("true"), false, ""},                // synthetic vector
		{"hello world", []byte("hello world"), false, ""},  // synthetic vector
	}
	for _, c := range cases {
		got, err := ParseCommandPayload(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("ParseCommandPayload(%q) = %x, ожидалась ошибка", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseCommandPayload(%q): %v", c.in, err)
			continue
		}
		if !bytes.Equal(got, c.want) {
			t.Errorf("ParseCommandPayload(%q) = %x, want %x", c.in, got, c.want)
		}
	}
}

// parseServiceDataToJSON и isPrintable нигде не используются (мёртвый код),
// их поведение тоже зафиксировано.
func TestSnapshotUnusedHelpers(t *testing.T) {
	if !isPrintable([]byte("a b~")) || isPrintable([]byte{0x1f}) || isPrintable([]byte{0x7f}) {
		t.Errorf("isPrintable: unexpected result")
	}
	cases := []struct {
		in   []byte
		want interface{}
	}{
		{nil, nil},
		{[]byte("abc"), "abc"},
		{[]byte{0xff, 0x00}, "ff00"},
	}
	for _, c := range cases {
		if got := parseServiceDataToJSON(c.in); !sameSnapValue(got, c.want) {
			t.Errorf("parseServiceDataToJSON(%x) = %#v, want %#v", c.in, got, c.want)
		}
	}
}
