package parser

import (
	"testing"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
)

// Снимки разбора ATC/PVVX (прошивки ATC_MiThermometer для LYWSD03MMC).
//
//	ATC1441 (13 байт, big-endian):    [MAC 6][temp s16 x0.1][hum u8][bat % u8][bat мВ u16][counter u8]
//	PVVX   (15 байт, little-endian):  [MAC 6][temp s16 x0.01][hum u16 x0.01][bat мВ u16][bat % u8][counter u8][flags u8]
//
// NOTE: current behaviour: во всех случаях humidity/battery/voltage имеют источник
// "ATC1441"; температура — "ATC1441" для формата ATC1441 и "ATC1441/PVVX" для PVVX.
// battery приходит как int, humidity и voltage — как float64.

var (
	atc  = from("ATC1441")
	pvvx = from("ATC1441/PVVX")
)

const (
	atc13  = "a4c138112233 00ff 32 64 0bbd 00"      // 25.5 °C, 50 %, 100 %, 3.005 В
	pvvx15 = "a4c138112233 6c08 ba17 d10b 57 01 00" // 21.56 °C, 60.74 %, 3.025 В, 87 %
	pvvx13 = "a4c138112233 6c08 ba17 d10b 57"       // PVVX, обрезанный до 13 байт
	pvvx14 = "a4c138112233 6c08 ba17 d10b 57 01"    // PVVX, обрезанный до 14 байт
	atc12  = "a4c138112233 00ff 32"                 // короче минимальной длины
)

// atcValues — снимок значений ATC/PVVX; tempSource — источник температуры.
func atcValues(temp float64, tempSource string, hum float64, batt int, volt float64) map[string]snapVal {
	return map[string]snapVal{
		"temp":     from(tempSource)(temp, "°C", "temp"),
		"humidity": atc(hum, "%", "humidity"),
		"battery":  atc(batt, "%", "battery"),
		"voltage":  atc(volt, "V", "voltage"),
	}
}

var (
	atcValues13  = atcValues(25.5, "ATC1441", 50, 100, 3.005)
	pvvxValues15 = atcValues(21.56, "ATC1441/PVVX", 60.74, 87, 3.025)
	// PVVX-пакет, обрезанный до 13 байт, читается как big-endian ATC1441.
	misreadValues = atcValues(2765.6, "ATC1441", 186, 23, 53.515)
	// Кадр в 14 байт не подходит ни под один формат: температура отсутствует,
	// остальные значения — нулевые.
	zeroValues = map[string]snapVal{
		"humidity": atc(float64(0), "%", "humidity"),
		"battery":  atc(0, "%", "battery"),
		"voltage":  atc(0.0, "V", "voltage"),
	}
)

func TestSnapshotATCServiceData(t *testing.T) {
	cases := []struct {
		name string
		hex  string
		want map[string]snapVal
	}{
		{"ATC1441 format 13 bytes big endian", atc13, atcValues13}, // synthetic vector
		{
			name: "ATC1441 negative temperature",
			hex:  "a4c138112233 ff9c 2a 64 0b9a 01", // synthetic vector
			want: atcValues(-10.0, "ATC1441", 42, 100, 2.97),
		},
		{"PVVX custom format 15 bytes little endian", pvvx15, pvvxValues15}, // synthetic vector
		{
			name: "PVVX negative temperature",
			hex:  "a4c138112233 0cfc 2c01 b00b 50 02 00", // synthetic vector
			want: atcValues(-10.12, "ATC1441/PVVX", 3, 80, 2.992),
		},
		{"PVVX with trailing byte", pvvx15 + " ff", pvvxValues15}, // synthetic vector
		{
			// NOTE: формат выбирается по длине кадра — так и задумано: по README
			// pvvx/ATC_MiThermometer ATC1441 = 13 байт данных (AD size 16), PVVX custom =
			// 15 байт (AD size 19). Обрезанный PVVX-кадр в эфире не встречается; тест
			// лишь фиксирует, что он читается как ATC1441.
			name: "PVVX truncated to 13 bytes is read as ATC1441",
			hex:  pvvx13, // synthetic vector
			want: misreadValues,
		},
		{
			// NOTE: current behaviour: кадр длины 14 байт не подходит ни под один формат,
			// но публикует нулевые humidity/battery/voltage (без температуры). Слабость
			// обработки некорректной длины; реальной прошивкой такой кадр не шлётся.
			name: "PVVX truncated to 14 bytes publishes zeros",
			hex:  pvvx14, // synthetic vector
			want: zeroValues,
		},
		{"12 bytes", atc12, nil},            // synthetic vector
		{"7 bytes", "a4c138112233 6c", nil}, // synthetic vector
		{"1 byte", "a4", nil},               // synthetic vector
		{"empty", "", nil},                  // synthetic vector
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, parseATCServiceData(mustHex(t, c.hex), time.Now()), c.want)
		})
	}
}

func TestSnapshotATCDispatch(t *testing.T) {
	// И в manufacturer data, и в service data 0x181A формат определяется по длине кадра
	// (13 — ATC1441, 15 — PVVX custom; см. README pvvx/ATC_MiThermometer).
	const atcCompany = "01 00" // company id 0x0001
	cases := []struct {
		name string
		adv  types.Advertisement
		want map[string]snapVal
	}{
		{
			name: "manufacturer data company 0x0001 atc 13 bytes", // synthetic vector
			adv:  mfrAdv(atcCompany + " " + atc13),
			want: withRaw(atcValues13, "0100"+compact(atc13)),
		},
		{
			name: "manufacturer data company 0x0001 pvvx 15 bytes", // synthetic vector
			adv:  mfrAdv(atcCompany + " " + pvvx15),
			want: withRaw(pvvxValues15, "0100"+compact(pvvx15)),
		},
		{
			name: "manufacturer data company 0x0001 14 bytes payload", // synthetic vector
			adv:  mfrAdv(atcCompany + " " + pvvx14),
			want: withRaw(zeroValues, "0100"+compact(pvvx14)),
		},
		{
			name: "manufacturer data company 0x0001 payload too short", // synthetic vector
			adv:  mfrAdv(atcCompany + " " + atc12),
			want: mfr("0100" + compact(atc12)),
		},
		{
			// NOTE: current behaviour: в manufacturer data распознаётся только
			// company id 0x0001; другой company id даёт только сырые данные.
			name: "manufacturer data other company", // synthetic vector
			adv:  mfrAdv("e0 00 " + atc13),
			want: mfr("e000" + compact(atc13)),
		},
		{"service data 181A atc 13 bytes", serviceAdv("181A", atc13), atcValues13},    // synthetic vector
		{"service data 181A pvvx 15 bytes", serviceAdv("181A", pvvx15), pvvxValues15}, // synthetic vector
		{
			// 2 байта в 181A — стандартная GATT-влажность (0x0BB8 = 3000 -> 30.00 %), не ATC.
			name: "service data 181A 2 bytes is gatt humidity", // synthetic vector
			adv:  serviceAdv("181A", "b80b"),
			want: one("humidity", from("service_data")(30.0, "%", "humidity")),
		},
		{"service data 181A pvvx truncated to 13 bytes", serviceAdv("181A", pvvx13), misreadValues}, // synthetic vector
		{"service data 181A pvvx truncated to 14 bytes", serviceAdv("181A", pvvx14), zeroValues},    // synthetic vector
		{"service data 181A 12 bytes", serviceAdv("181A", atc12), nil},                              // synthetic vector
		{"service data 181A empty", serviceAdv("181A", ""), nil},                                    // synthetic vector
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, ParseBLEDataWithBindKey(c.adv, &types.BLEConfig{}, nil), c.want)
		})
	}
}
