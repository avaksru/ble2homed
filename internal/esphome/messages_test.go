package esphome

import (
	"bytes"
	"errors"
	"reflect"
	"testing"
)

// The golden message bodies below were produced by the protobuf classes of
// aioesphomeapi (api_pb2) and match the field numbers of api.proto. The
// keepalive_interval field (5) of HelloResponse was appended by hand: it is
// newer than the released aioesphomeapi.
var (
	goldenHelloRespPayload = mustHex(
		"08 01" + // api_version_major = 1
			"10 14" + // api_version_minor = 20
			"1a 09 32 30 32 36 2e 31 32 2e 30" + // server_info = "2026.12.0"
			"22 11 6c 69 76 69 6e 67 2d 72 6f 6f 6d 2d 70 72 6f 78 79" + // name = "living-room-proxy"
			"28 3c") // keepalive_interval = 60

	goldenDeviceInfoPayload = mustHex(
		"12 11 6c 69 76 69 6e 67 2d 72 6f 6f 6d 2d 70 72 6f 78 79" + // 2 name
			"1a 11 41 43 3a 42 43 3a 33 32 3a 38 39 3a 30 45 3a 41 39" + // 3 mac_address = "AC:BC:32:89:0E:A9"
			"22 09 32 30 32 36 2e 31 32 2e 30" + // 4 esphome_version = "2026.12.0"
			"32 08 65 73 70 33 32 64 65 76" + // 6 model = "esp32dev"
			"6a 0b 4c 69 76 69 6e 67 20 72 6f 6f 6d" + // 13 friendly_name = "Living room"
			"78 7f" + // 15 bluetooth_proxy_feature_flags = 0x7F
			"92 01 11 41 43 3a 42 43 3a 33 32 3a 38 39 3a 30 45 3a 41 41") // 18 bluetooth_mac_address = "AC:BC:32:89:0E:AA"

	goldenHelloResponse = HelloResponse{
		APIMajor: 1, APIMinor: 20, ServerInfo: "2026.12.0", Name: "living-room-proxy", KeepaliveSeconds: 60,
	}
	goldenDeviceInfo = DeviceInfo{
		Name:                       "living-room-proxy",
		MACAddress:                 "AC:BC:32:89:0E:A9",
		ESPHomeVersion:             "2026.12.0",
		Model:                      "esp32dev",
		FriendlyName:               "Living room",
		BluetoothProxyFeatureFlags: 0x7F,
		BluetoothMACAddress:        "AC:BC:32:89:0E:AA",
	}
)

func TestDecodeHelloResponse(t *testing.T) {
	got, err := decodeHelloResponse(goldenHelloRespPayload)
	if err != nil {
		t.Fatal(err)
	}
	if got != goldenHelloResponse {
		t.Errorf("got %+v, want %+v", got, goldenHelloResponse)
	}
	// An empty message (older device, defaults only) decodes to zero values.
	if got, err := decodeHelloResponse(nil); err != nil || got != (HelloResponse{}) {
		t.Errorf("empty: %+v, %v", got, err)
	}
}

func TestDecodeDeviceInfo(t *testing.T) {
	got, err := decodeDeviceInfo(goldenDeviceInfoPayload)
	if err != nil {
		t.Fatal(err)
	}
	if got != goldenDeviceInfo {
		t.Errorf("got %+v, want %+v", got, goldenDeviceInfo)
	}
}

// Fields added after this client was written must not break it.
func TestDecodeIgnoresUnknownFields(t *testing.T) {
	// field 30 (varint), field 31 (bytes), field 255 (two byte tag, fixed32)
	extra := mustHex("f0 01 2a fa 01 03 61 62 63 fd 0f 01 02 03 04")
	for _, tc := range []struct {
		name string
		dec  func([]byte) error
		base []byte
	}{
		{"hello", func(b []byte) error { _, err := decodeHelloResponse(b); return err }, goldenHelloRespPayload},
		{"device info", func(b []byte) error { _, err := decodeDeviceInfo(b); return err }, goldenDeviceInfoPayload},
	} {
		for _, buf := range [][]byte{append(append([]byte{}, tc.base...), extra...), append(append([]byte{}, extra...), tc.base...)} {
			if err := tc.dec(buf); err != nil {
				t.Errorf("%s with unknown fields: %v", tc.name, err)
			}
		}
	}
	if got, err := decodeHelloResponse(append(append([]byte{}, extra...), goldenHelloRespPayload...)); err != nil || got != goldenHelloResponse {
		t.Errorf("hello with unknown fields: %+v, %v", got, err)
	}
}

func TestDecodeRejectsTruncated(t *testing.T) {
	for _, tc := range []struct {
		name string
		dec  func([]byte) error
		base []byte
	}{
		{"hello", func(b []byte) error { _, err := decodeHelloResponse(b); return err }, goldenHelloRespPayload},
		{"device info", func(b []byte) error { _, err := decodeDeviceInfo(b); return err }, goldenDeviceInfoPayload},
		{"raw ads", func(b []byte) error { _, err := decodeRawAdvertisements(b); return err }, goldenRawAdvsFrame[3:]},
	} {
		// Cut anywhere: the result is either a clean decode (the cut falls on
		// a field boundary) or ErrMalformed, never another error or a panic.
		for cut := 0; cut < len(tc.base); cut++ {
			if err := tc.dec(tc.base[:cut]); err != nil && !errors.Is(err, ErrMalformed) {
				t.Errorf("%s cut to %d bytes: err = %v", tc.name, cut, err)
			}
		}
		// Dropping the last byte always cuts into the last field's value.
		if err := tc.dec(tc.base[:len(tc.base)-1]); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s cut inside the last field: err = %v, want ErrMalformed", tc.name, err)
		}
	}
}

func TestClientMessagesMatchProtobufOutput(t *testing.T) {
	if got := subscribeRawRequest(); !bytes.Equal(got, []byte{0x08, 0x01}) {
		t.Errorf("subscribeRawRequest = %x, want 08 01", got)
	}
	// BluetoothScannerSetModeRequest(mode=1) and (mode=0).
	if got := scannerModeRequest(ScannerModeActive); !bytes.Equal(got, []byte{0x08, 0x01}) {
		t.Errorf("scannerModeRequest(active) = %x, want 08 01", got)
	}
	if got := scannerModeRequest(ScannerModePassive); len(got) != 0 {
		t.Errorf("scannerModeRequest(passive) = %x, want empty", got)
	}
}

func TestDecodeRawAdvertisements(t *testing.T) {
	ads, err := decodeRawAdvertisements(goldenRawAdvsFrame[3:])
	if err != nil {
		t.Fatal(err)
	}
	want := []RawAdvertisement{
		{
			Address:     0xA4C1385D0B7E,
			RSSI:        -67,
			AddressType: 1,
			Data:        mustHex("02 01 06 03 03 e1 ff 0a ff a4 c1 38 5d 0b 7e 04 12 01 64 0d 10"),
		},
		{
			Address:     0x001A220E68B4,
			RSSI:        0,
			AddressType: 0,
			Data:        mustHex("02 01 04"),
		},
	}
	if !reflect.DeepEqual(ads, want) {
		t.Errorf("got %+v, want %+v", ads, want)
	}
}

func TestDecodeRawAdvertisementsEdgeCases(t *testing.T) {
	if ads, err := decodeRawAdvertisements(nil); err != nil || len(ads) != 0 {
		t.Errorf("empty message: %v, %v", ads, err)
	}
	// An entry without data (device sent an empty advertisement).
	ads, err := decodeRawAdvertisements(mustHex("0a 02 08 39"))
	if err != nil || len(ads) != 1 || ads[0].Address != 0x39 || ads[0].Data != nil {
		t.Errorf("entry without data: %+v, %v", ads, err)
	}
	// Unknown fields inside an entry are skipped.
	ads, err = decodeRawAdvertisements(mustHex("0a 04 08 39 20 7b"))
	if err != nil || len(ads) != 1 || ads[0].Address != 0x39 {
		t.Errorf("entry with unknown field: %+v, %v", ads, err)
	}
	// A malformed entry fails the whole batch.
	if _, err := decodeRawAdvertisements(mustHex("0a 04 08 39 22 7b")); !errors.Is(err, ErrMalformed) {
		t.Errorf("malformed entry: err = %v, want ErrMalformed", err)
	}
}
