package advdata

import (
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/avaksru/ble2homed/pkg/types"
	"tinygo.org/x/bluetooth"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatalf("bad hex %q: %v", s, err)
	}
	return b
}

const (
	uuidFCD2 = "0000fcd2-0000-1000-8000-00805f9b34fb"
	uuidFE95 = "0000fe95-0000-1000-8000-00805f9b34fb"
	uuidFEAA = "0000feaa-0000-1000-8000-00805f9b34fb"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    Fields
		wantErr error
	}{
		{
			// Термометр LYWSD03MMC на прошивке pvvx в режиме BTHome v2:
			// flags, service data FCD2 (battery 100 %, temperature 25.06 °C),
			// complete name.
			name: "pvvx BTHome v2 with name",
			raw:  "020106 0b16d2fc4000a10164 02ca09 0909 4154435f31323334",
			want: Fields{
				Flags: 0x06, HasFlags: true,
				Name:        "ATC_1234",
				ServiceData: []types.ServiceData{{UUID: uuidFCD2, Data: []byte{0x40, 0x00, 0xa1, 0x01, 0x64, 0x02, 0xca, 0x09}}},
			},
		},
		{
			// iBeacon: Apple (0x004C), тип 0x02, длина 0x15.
			name: "iBeacon manufacturer data",
			raw:  "020106 1aff4c000215 fda50693a4e24fb1afcfc6eb07647825 2711 4cb9 c5",
			want: Fields{
				Flags: 0x06, HasFlags: true,
				Manufacturer: []Manufacturer{{CompanyID: 0x004c, Data: mustHex(t, "0215fda50693a4e24fb1afcfc6eb0764782527114cb9c5")}},
			},
		},
		{
			name: "empty input",
			raw:  "",
			want: Fields{},
		},
		{
			// Нулевая длина — конец данных, остаток считается padding.
			name: "zero length terminates",
			raw:  "020106 00 0909 41",
			want: Fields{Flags: 0x06, HasFlags: true},
		},
		{
			name:    "truncated structure keeps parsed part",
			raw:     "020106 0509 4142",
			want:    Fields{Flags: 0x06, HasFlags: true},
			wantErr: ErrTruncated,
		},
		{
			name:    "length byte without type",
			raw:     "020106 01",
			want:    Fields{Flags: 0x06, HasFlags: true},
			wantErr: ErrTruncated,
		},
		{
			// Длина 1: только тип, данных нет — пустое имя, флаги без значения.
			name: "type without data",
			raw:  "0109 0101",
			want: Fields{},
		},
		{
			name: "shortened name used without complete",
			raw:  "0308 4d4a",
			want: Fields{Name: "MJ"},
		},
		{
			name: "complete name wins over shortened, first of each",
			raw:  "0308 4d4a 0409 414243 0409 58595a",
			want: Fields{Name: "ABC"},
		},
		{
			name: "duplicate service data uuid keeps last value",
			raw:  "0416 95fe 01 0416 d2fc 02 0416 95fe 03",
			want: Fields{ServiceData: []types.ServiceData{
				{UUID: uuidFE95, Data: []byte{0x03}},
				{UUID: uuidFCD2, Data: []byte{0x02}},
			}},
		},
		{
			name: "32-bit service data",
			raw:  "0620 78563412 aa",
			want: Fields{ServiceData: []types.ServiceData{{UUID: "12345678-0000-1000-8000-00805f9b34fb", Data: []byte{0xaa}}}},
		},
		{
			name: "128-bit service data",
			raw:  "1321 fb349b5f80000080001000002a180000 bbcc",
			want: Fields{ServiceData: []types.ServiceData{{UUID: "0000182a-0000-1000-8000-00805f9b34fb", Data: []byte{0xbb, 0xcc}}}},
		},
		{
			name: "service data with empty payload",
			raw:  "0316 aafe",
			want: Fields{ServiceData: []types.ServiceData{{UUID: uuidFEAA, Data: []byte{}}}},
		},
		{
			name:    "service data shorter than uuid",
			raw:     "0216 aa 020106",
			want:    Fields{Flags: 0x06, HasFlags: true},
			wantErr: ErrMalformed,
		},
		{
			name:    "manufacturer data shorter than company id",
			raw:     "02ff 4c",
			want:    Fields{},
			wantErr: ErrMalformed,
		},
		{
			name: "multiple manufacturer records kept in order",
			raw:  "03ff 0000 05ff 4c00 0102",
			want: Fields{Manufacturer: []Manufacturer{
				{CompanyID: 0, Data: []byte{}},
				{CompanyID: 0x004c, Data: []byte{0x01, 0x02}},
			}},
		},
		{
			name: "service uuid lists 16/32/128-bit",
			raw:  "0503 0f18 1a18 0505 78563412 1107 fb349b5f80000080001000002a180000",
			want: Fields{Services: []string{
				"0000180f-0000-1000-8000-00805f9b34fb",
				"0000181a-0000-1000-8000-00805f9b34fb",
				"12345678-0000-1000-8000-00805f9b34fb",
				"0000182a-0000-1000-8000-00805f9b34fb",
			}},
		},
		{
			name:    "uuid list with odd length",
			raw:     "0403 0f18 1a",
			want:    Fields{Services: []string{"0000180f-0000-1000-8000-00805f9b34fb"}},
			wantErr: ErrMalformed,
		},
		{
			name: "unknown types are skipped",
			raw:  "030a f4ff 020106",
			want: Fields{Flags: 0x06, HasFlags: true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(mustHex(t, tt.raw))
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

// UUIDString должен давать ровно ту строку, что tinygo, — от неё зависят
// сравнения UUID в парсерах.
func TestUUIDStringMatchesTinygo(t *testing.T) {
	for _, u16 := range []uint16{0x0000, 0x180f, 0x181a, 0x181b, 0xfcd2, 0xfe95, 0xfeaa, 0xffff} {
		le := []byte{byte(u16), byte(u16 >> 8)}
		if got, want := UUIDString(le), bluetooth.New16BitUUID(u16).String(); got != want {
			t.Errorf("16-bit %04x: got %s, want %s", u16, got, want)
		}
	}
	u32 := uint32(0x12345678)
	if got, want := UUIDString([]byte{0x78, 0x56, 0x34, 0x12}), bluetooth.New32BitUUID(u32).String(); got != want {
		t.Errorf("32-bit: got %s, want %s", got, want)
	}
	be := [16]byte{0x6e, 0x40, 0x00, 0x01, 0xb5, 0xa3, 0xf3, 0x93, 0xe0, 0xa9, 0xe5, 0x0e, 0x24, 0xdc, 0xca, 0x9e}
	le := make([]byte, 16)
	for i := range be {
		le[i] = be[15-i]
	}
	if got, want := UUIDString(le), bluetooth.NewUUID(be).String(); got != want {
		t.Errorf("128-bit: got %s, want %s", got, want)
	}
	if got := UUIDString([]byte{1, 2, 3}); got != "" {
		t.Errorf("3-byte uuid: got %q, want empty", got)
	}
}

func TestManufacturerBytes(t *testing.T) {
	tests := []struct {
		name string
		in   []Manufacturer
		want []byte
	}{
		{"nil", nil, nil},
		{"only zero company", []Manufacturer{{CompanyID: 0, Data: []byte{1}}}, nil},
		{"skips zero company", []Manufacturer{{CompanyID: 0, Data: []byte{1}}, {CompanyID: 0x0499, Data: []byte{5, 6}}, {CompanyID: 0x004c}}, []byte{0x99, 0x04, 5, 6}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ManufacturerBytes(tt.in); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %x, want %x", got, tt.want)
			}
		})
	}
}

func TestFill(t *testing.T) {
	t.Run("no raw leaves advertisement untouched", func(t *testing.T) {
		adv := types.Advertisement{Addr: "AA:BB:CC:DD:EE:FF", Name: "x"}
		want := adv
		if err := Fill(&adv); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(adv, want) {
			t.Errorf("got %+v, want %+v", adv, want)
		}
	})

	t.Run("fills empty fields from raw", func(t *testing.T) {
		adv := types.Advertisement{Raw: mustHex(t, "0909 4154435f31323334 0416 d2fc 40 05ff 9904 0102")}
		if err := Fill(&adv); err != nil {
			t.Fatal(err)
		}
		if adv.Name != "ATC_1234" {
			t.Errorf("Name = %q", adv.Name)
		}
		if !reflect.DeepEqual(adv.Manufacturer, []byte{0x99, 0x04, 0x01, 0x02}) {
			t.Errorf("Manufacturer = %x", adv.Manufacturer)
		}
		if want := []types.ServiceData{{UUID: uuidFCD2, Data: []byte{0x40}}}; !reflect.DeepEqual(adv.ServiceData, want) {
			t.Errorf("ServiceData = %+v", adv.ServiceData)
		}
	})

	t.Run("does not override fields set by source", func(t *testing.T) {
		adv := types.Advertisement{
			Name:         "keep",
			Manufacturer: []byte{1, 2},
			ServiceData:  []types.ServiceData{{UUID: "x"}},
			Raw:          mustHex(t, "0309 4142 04ff 4c00 01 0416 d2fc 40"),
		}
		_ = Fill(&adv)
		if adv.Name != "keep" || !reflect.DeepEqual(adv.Manufacturer, []byte{1, 2}) || adv.ServiceData[0].UUID != "x" {
			t.Errorf("fields overridden: %+v", adv)
		}
	})

	t.Run("truncated raw applies parsed part and reports error", func(t *testing.T) {
		adv := types.Advertisement{Raw: mustHex(t, "0309 4142 0516 d2fc")}
		if err := Fill(&adv); !errors.Is(err, ErrTruncated) {
			t.Fatalf("err = %v, want ErrTruncated", err)
		}
		if adv.Name != "AB" || adv.ServiceData != nil {
			t.Errorf("got %+v", adv)
		}
	})
}
