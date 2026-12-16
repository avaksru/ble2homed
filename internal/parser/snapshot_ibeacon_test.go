package parser

import (
	"testing"

	"github.com/avaksru/ble2homed/pkg/types"
)

// Снимки разбора iBeacon (manufacturer data Apple):
//
//	[4C 00][02 15][uuid 16 байт BE][major u16 BE][minor u16 BE][tx power s8]
//
// UUID и major/minor — пример Radius Networks из описания формата iBeacon.

var ib = from("ibeacon")

const radiusUUID = "FDA50693 A4E24FB1 AFCFC6EB 07647825"

func beacon(uuid, major, minor, tx string) string {
	return "4C 00 02 15 " + uuid + " " + major + " " + minor + " " + tx
}

func ibeaconWant(uuid string, major, minor int, tx int8) map[string]snapVal {
	return map[string]snapVal{
		"ibeacon_uuid":     ib(uuid, "", "uuid"),
		"ibeacon_major":    ib(major, "", "major"),
		"ibeacon_minor":    ib(minor, "", "minor"),
		"ibeacon_tx_power": ib(tx, "dBm", "tx_power"),
	}
}

func TestSnapshotIBeacon(t *testing.T) {
	cases := []struct {
		name string
		hex  string
		want map[string]snapVal
	}{
		{
			name: "radius networks example",
			hex:  beacon(radiusUUID, "0001", "0002", "C5"), // synthetic vector
			want: ibeaconWant("fda50693-a4e2-4fb1-afcf-c6eb07647825", 1, 2, -59),
		},
		{
			name: "max major minor positive tx power",
			hex:  beacon(radiusUUID, "FFFF", "FFFF", "7F"), // synthetic vector
			want: ibeaconWant("fda50693-a4e2-4fb1-afcf-c6eb07647825", 65535, 65535, 127),
		},
		{
			name: "zero major minor tx power -128",
			hex:  beacon(radiusUUID, "0000", "0000", "80"), // synthetic vector
			want: ibeaconWant("fda50693-a4e2-4fb1-afcf-c6eb07647825", 0, 0, -128),
		},
		{
			// NOTE: current behaviour: UUID всегда в нижнем регистре.
			name: "all zero uuid",
			hex:  beacon("00000000 00000000 00000000 00000000", "1234", "5678", "C0"), // synthetic vector
			want: ibeaconWant("00000000-0000-0000-0000-000000000000", 0x1234, 0x5678, -64),
		},
		{
			name: "all ff uuid",
			hex:  beacon("FFFFFFFF FFFFFFFF FFFFFFFF FFFFFFFF", "0001", "0001", "00"), // synthetic vector
			want: ibeaconWant("ffffffff-ffff-ffff-ffff-ffffffffffff", 1, 1, 0),
		},
		{
			// NOTE: current behaviour: лишние байты после 25 игнорируются.
			name: "trailing bytes",
			hex:  beacon(radiusUUID, "0001", "0002", "C5") + " DE AD", // synthetic vector
			want: ibeaconWant("fda50693-a4e2-4fb1-afcf-c6eb07647825", 1, 2, -59),
		},
		{"empty", "", nil}, // synthetic vector
		{"24 bytes", "4C 00 02 15 " + radiusUUID + " 0001 0002", nil},                   // synthetic vector
		{"header only", "4C 00 02 15", nil},                                             // synthetic vector
		{"wrong company id", "4D 00 02 15 " + radiusUUID + " 0001 0002 C5", nil},        // synthetic vector
		{"company id big endian", "00 4C 02 15 " + radiusUUID + " 0001 0002 C5", nil},   // synthetic vector
		{"wrong subtype 0x02 0x16", "4C 00 02 16 " + radiusUUID + " 0001 0002 C5", nil}, // synthetic vector
		{"wrong subtype 0x01 0x15", "4C 00 01 15 " + radiusUUID + " 0001 0002 C5", nil}, // synthetic vector
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, parseIBeacon(mfrAdv(c.hex)), c.want)
		})
	}
}

func TestSnapshotIBeaconDispatch(t *testing.T) {
	frame := beacon(radiusUUID, "0001", "0002", "C5")
	raw := mfr(compact(frame))
	want := withRaw(ibeaconWant("fda50693-a4e2-4fb1-afcf-c6eb07647825", 1, 2, -59), compact(frame))

	cases := []struct {
		name string
		cfg  types.BLEConfig
		want map[string]snapVal
	}{
		{"default", types.BLEConfig{}, want}, // synthetic vector
		{"ibeacon disabled keeps raw manufacturer data", types.BLEConfig{DisableIBeacon: true}, raw},                                                      // synthetic vector
		{"raw manufacturer data disabled", types.BLEConfig{DisableManufacturerRaw: true}, ibeaconWant("fda50693-a4e2-4fb1-afcf-c6eb07647825", 1, 2, -59)}, // synthetic vector
		{"both disabled", types.BLEConfig{DisableIBeacon: true, DisableManufacturerRaw: true}, nil},                                                       // synthetic vector
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, ParseBLEDataWithBindKey(mfrAdv(frame), &c.cfg, nil), c.want)
		})
	}
}
