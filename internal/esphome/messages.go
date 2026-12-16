package esphome

import "errors"

// Message type numbers, as assigned by `option (id)` in api.proto.
const (
	msgHelloRequest                       = 1
	msgHelloResponse                      = 2
	msgDisconnectRequest                  = 5
	msgDisconnectResponse                 = 6
	msgPingRequest                        = 7
	msgPingResponse                       = 8
	msgDeviceInfoRequest                  = 9
	msgDeviceInfoResponse                 = 10
	msgSubscribeBluetoothLEAdvertisements = 66
	msgBluetoothLERawAdvertisements       = 93
	msgBluetoothScannerSetMode            = 127
)

// API version declared in HelloRequest. The device logs the client version
// but does not change its messages based on it.
const (
	apiVersionMajor = 1
	apiVersionMinor = 9
)

// BluetoothProxyFeature bits of DeviceInfoResponse.bluetooth_proxy_feature_flags.
const (
	FeaturePassiveScan             = 1 << 0
	FeatureActiveConnections       = 1 << 1
	FeatureRemoteCaching           = 1 << 2
	FeaturePairing                 = 1 << 3
	FeatureCacheClearing           = 1 << 4
	FeatureRawAdvertisements       = 1 << 5
	FeatureStateAndMode            = 1 << 6
	FeatureConnectionParamsSetting = 1 << 7
)

// flagSubscribeRaw is the only value of SubscribeBluetoothLEAdvertisementsRequest.flags.
const flagSubscribeRaw = 1 << 0

// BluetoothScannerMode values of BluetoothScannerSetModeRequest.mode.
const (
	ScannerModePassive uint32 = 0
	ScannerModeActive  uint32 = 1
)

// ErrNoRawAdvertisements is returned by a device whose Bluetooth proxy does
// not offer raw advertisements, the only format this client can use.
var ErrNoRawAdvertisements = errors.New("esphome: device does not support raw BLE advertisements")

// ErrUnsupportedAPIVersion is returned for a device with another major API version.
var ErrUnsupportedAPIVersion = errors.New("esphome: unsupported API version")

// helloRequest encodes HelloRequest{client_info}.
func helloRequest(clientInfo string) []byte {
	var e encoder
	e.str(1, clientInfo)
	e.uint32(2, apiVersionMajor)
	e.uint32(3, apiVersionMinor)
	return e.buf
}

// subscribeRawRequest asks for BluetoothLERawAdvertisementsResponse batches.
func subscribeRawRequest() []byte {
	var e encoder
	e.uint32(1, flagSubscribeRaw)
	return e.buf
}

// scannerModeRequest encodes BluetoothScannerSetModeRequest.
func scannerModeRequest(mode uint32) []byte {
	var e encoder
	e.uint32(1, mode)
	return e.buf
}

// HelloResponse is the device's answer to HelloRequest.
type HelloResponse struct {
	APIMajor         uint32
	APIMinor         uint32
	ServerInfo       string // ESPHome version of the device
	Name             string // device name (hostname)
	KeepaliveSeconds uint32 // 0 when the device uses its default interval
}

func decodeHelloResponse(payload []byte) (HelloResponse, error) {
	var r HelloResponse
	d := &decoder{buf: payload}
	for d.next() {
		switch d.field {
		case 1:
			r.APIMajor = uint32(d.uint())
		case 2:
			r.APIMinor = uint32(d.uint())
		case 3:
			r.ServerInfo = string(d.bytes())
		case 4:
			r.Name = string(d.bytes())
		case 5:
			r.KeepaliveSeconds = uint32(d.uint())
		default:
			d.skip()
		}
	}
	return r, d.Err()
}

// DeviceInfo holds the fields of DeviceInfoResponse used by this client.
type DeviceInfo struct {
	Name                       string
	MACAddress                 string // Wi-Fi/Ethernet MAC of the device
	ESPHomeVersion             string
	Model                      string
	FriendlyName               string
	BluetoothMACAddress        string
	BluetoothProxyFeatureFlags uint32
}

func decodeDeviceInfo(payload []byte) (DeviceInfo, error) {
	var r DeviceInfo
	d := &decoder{buf: payload}
	for d.next() {
		switch d.field {
		case 2:
			r.Name = string(d.bytes())
		case 3:
			r.MACAddress = string(d.bytes())
		case 4:
			r.ESPHomeVersion = string(d.bytes())
		case 6:
			r.Model = string(d.bytes())
		case 13:
			r.FriendlyName = string(d.bytes())
		case 15:
			r.BluetoothProxyFeatureFlags = uint32(d.uint())
		case 18:
			r.BluetoothMACAddress = string(d.bytes())
		default:
			d.skip()
		}
	}
	return r, d.Err()
}

// RawAdvertisement is one entry of a BluetoothLERawAdvertisementsResponse.
type RawAdvertisement struct {
	Address     uint64 // MAC address, most significant byte first
	RSSI        int32  // dBm
	AddressType uint32 // 0 public, 1 random (Bluetooth Core values)
	Data        []byte // AD structures: advertising data followed by scan response
}

// decodeRawAdvertisements decodes BluetoothLERawAdvertisementsResponse. The
// Data fields alias payload, which must stay unmodified while they are used.
func decodeRawAdvertisements(payload []byte) ([]RawAdvertisement, error) {
	var ads []RawAdvertisement
	d := &decoder{buf: payload}
	for d.next() {
		if d.field != 1 {
			d.skip()
			continue
		}
		body := d.bytes()
		if d.Err() != nil {
			break
		}
		var a RawAdvertisement
		ad := &decoder{buf: body}
		for ad.next() {
			switch ad.field {
			case 1:
				a.Address = ad.uint()
			case 2:
				a.RSSI = ad.sint32()
			case 3:
				a.AddressType = uint32(ad.uint())
			case 4:
				a.Data = ad.bytes()
			default:
				ad.skip()
			}
		}
		if err := ad.Err(); err != nil {
			return nil, err
		}
		ads = append(ads, a)
	}
	return ads, d.Err()
}
