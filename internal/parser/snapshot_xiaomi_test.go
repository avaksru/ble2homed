package parser

import (
	"testing"
	"time"
)

// Снимки разбора Xiaomi MiBeacon (service data 0xFE95).
//
// Раскладка кадра MiBeacon:
//
//	[frame control u16 LE][product id u16 LE][frame counter]
//	(по спецификации version = frame control >> 12, т. е. старший полубайт байта 1;
//	парсер берёт старший полубайт байта 2 — см. NOTE в TestSnapshotXiaomiEncrypted)
//	[MAC 6 байт, если бит 4][capabilities 1 байт, если бит 5][объекты...]
//
// объект: [type u16 LE][len u8][data]; например температура 0x1004 -> 04 10 02 e4 00. Байты в таблице собраны по этой раскладке
// (заголовок 50 20 aa 01 — LYWSDCGQ, флаги MAC+event), пакеты термометра
// MMC-W505 — реальные, с устройства.

var (
	xm = from("Xiaomi LYWSD02")
	xt = from("Xiaomi body thermometer")
	// lywsd — заголовок LYWSDCGQ: frame control 0x2050 (MAC + event), version 2, product 0x01aa.
	lywsd = "50 20 aa 01 19 9c3e6a8d7cc4 "
)

func TestSnapshotXiaomiPlain(t *testing.T) {
	cases := []struct {
		name string
		hex  string
		want map[string]snapVal
	}{
		{
			name: "temp humidity with mac",
			hex:  lywsd + "0d10 04 e400 c801", // synthetic vector
			want: map[string]snapVal{
				"temp":     xm(22.8, "°C", "temp"),
				"humidity": xm(45.6, "%", "humidity"),
			},
		},
		{
			name: "no mac flag",
			hex:  "40 20 aa 01 1a 0d10 04 e400 c801", // synthetic vector
			want: map[string]snapVal{
				"temp":     xm(22.8, "°C", "temp"),
				"humidity": xm(45.6, "%", "humidity"),
			},
		},
		{
			name: "capabilities flag",
			hex:  "60 20 aa 01 1b 01 0d10 04 e400 c801", // synthetic vector
			want: map[string]snapVal{
				"temp":     xm(22.8, "°C", "temp"),
				"humidity": xm(45.6, "%", "humidity"),
			},
		},
		{
			name: "mac and capabilities flags",
			hex:  "70 20 aa 01 1c 9c3e6a8d7cc4 01 0d10 04 e400 c801", // synthetic vector
			want: map[string]snapVal{
				"temp":     xm(22.8, "°C", "temp"),
				"humidity": xm(45.6, "%", "humidity"),
			},
		},
		{
			name: "several objects in one frame",
			hex:  "40 20 aa 01 1d 0410 02 e400 0a10 01 64 0610 02 c801", // synthetic vector
			want: map[string]snapVal{
				"temp":     xm(22.8, "°C", "temp"),
				"battery":  xm(100, "%", "battery"),
				"humidity": xm(45.6, "%", "humidity"),
			},
		},
		{
			name: "temperature only",
			hex:  "40 20 aa 01 1e 0410 02 e400", // synthetic vector
			want: one("temp", xm(22.8, "°C", "temp")),
		},
		{
			name: "negative temperature",
			hex:  "40 20 aa 01 1f 0410 02 f4fe", // synthetic vector
			want: one("temp", xm(-26.8, "°C", "temp")),
		},
		{
			name: "humidity only",
			hex:  "40 20 aa 01 20 0610 02 c801", // synthetic vector
			want: one("humidity", xm(45.6, "%", "humidity")),
		},
		{
			name: "battery only",
			hex:  "40 20 aa 01 21 0a10 01 5a", // synthetic vector
			want: one("battery", xm(90, "%", "battery")),
		},
		{
			// NOTE: current behaviour: MAC и product id в результат не попадают,
			// источник всегда "Xiaomi LYWSD02" независимо от модели устройства.
			name: "other product id HHCCJCY01",
			hex:  "50 20 98 00 22 9c3e6a8d7cc4 0410 02 e400 0610 02 c801", // synthetic vector
			want: map[string]snapVal{
				"temp":     xm(22.8, "°C", "temp"),
				"humidity": xm(45.6, "%", "humidity"),
			},
		},
		{
			name: "unknown object type is skipped",
			hex:  "40 20 aa 01 23 3412 02 beef 0a10 01 64", // synthetic vector
			want: one("battery", xm(100, "%", "battery")),
		},
		{
			name: "truncated last object keeps earlier",
			hex:  "40 20 aa 01 24 0a10 01 64 0d10 04 e400 c8", // synthetic vector
			want: one("battery", xm(100, "%", "battery")),
		},
		{
			// NOTE: current behaviour: флаги factory new / connected / central /
			// custom data / subtitle / binding на разбор не влияют.
			name: "other frame control flags ignored",
			hex:  "73 03 aa 01 25 9c3e6a8d7cc4 01 0d10 04 e400 c801", // synthetic vector
			want: map[string]snapVal{
				"temp":     xm(22.8, "°C", "temp"),
				"humidity": xm(45.6, "%", "humidity"),
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, ParseXiaomiServiceData(mustHex(t, c.hex), "", time.Now()), c.want)
		})
	}
}

func TestSnapshotXiaomiBodyTemperature(t *testing.T) {
	// MMC-W505 (product 0x0391): объект 0x000A (байты 0a 00) — температура тела, x0.01 °C.
	cases := []struct {
		name string
		hex  string
		want map[string]snapVal
	}{
		// реальные пакеты с термометра D9:01:D0:71:7B:13
		{"measured 1", "70 22 91 03 21 137b71d001d9 09 0a00 02 680e 07", one("temp", xt(36.88, "°C", "temp"))},
		{"measured 2", "70 22 91 03 4a 137b71d001d9 09 0a00 02 720e 05", one("temp", xt(36.98, "°C", "temp"))},
		// эталонный пакет из тестов Bluetooth-Devices/xiaomi-ble
		{"reference", "70 22 91 03 0f dbab531824d0 09 0a00 02 750d 07", one("temp", xt(34.45, "°C", "temp"))},
		// пакет «покоя» (0.00 °C) не даёт температуру
		{"idle 0.00", "70 22 91 03 04 137b71d001d9 09 0a00 02 0000 01", nil},
		{"negative", "70 22 91 03 01 137b71d001d9 09 0a00 02 f4fe 07", one("temp", xt(-2.68, "°C", "temp"))}, // synthetic vector
		{"fever", "70 22 91 03 02 137b71d001d9 09 0a00 02 e803 07", one("temp", xt(10.0, "°C", "temp"))},     // synthetic vector
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, ParseXiaomiServiceData(mustHex(t, c.hex), "", time.Now()), c.want)
		})
	}
}

func TestSnapshotXiaomiRejected(t *testing.T) {
	cases := []struct {
		name string
		hex  string
	}{
		{"empty", ""},                 // synthetic vector
		{"one byte", "50"},            // synthetic vector
		{"four bytes", "50 20 aa 01"}, // synthetic vector
		{"no event flag", "10 20 aa 01 26 9c3e6a8d7cc4"},                                // synthetic vector
		{"zero frame control", "00 20 aa 01 27 0410 02 e400"},                           // synthetic vector
		{"event flag without payload", "40 20 aa 01 28"},                                // synthetic vector
		{"mac flag mac truncated", "50 20 aa 01 29 9c3e6a8d7c"},                         // synthetic vector
		{"mac flag mac only", "50 20 aa 01 2a 9c3e6a8d7cc4"},                            // synthetic vector
		{"capabilities flag without byte", "60 20 aa 01 2b"},                            // synthetic vector
		{"mac and capabilities capability byte missing", "70 20 aa 01 2c 9c3e6a8d7cc4"}, // synthetic vector
		{"truncated only object", "40 20 aa 01 2d 0d10 04 e400"},                        // synthetic vector
		{"object with data shorter than needed", "40 20 aa 01 2e 0410 02 e4"},           // synthetic vector
		{"object with zero length", "40 20 aa 01 2f 0410 00"},                           // synthetic vector
		{"object header only", "40 20 aa 01 30 1004"},                                   // synthetic vector
		// NOTE: current behaviour: illuminance (0x1007), moisture (0x1008),
		// fertility (0x1009), button (0x1001), moving with light (0x000F)
		// объявлены константами, но не разбираются.
		{"known but unsupported object types", "40 20 aa 01 31 0710 01 2c 0810 02 2c01 0910 02 2c01 0110 01 01 0f00 01 01"}, // synthetic vector
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, ParseXiaomiServiceData(mustHex(t, c.hex), "", time.Now()), nil)
		})
	}
}

// Зашифрованные кадры.
//
// NOTE: current behaviour (confirmed bug): зашифрованные кадры всегда дают пустой результат.
// Источник: Bluetooth-Devices/xiaomi-ble parser.py (bindkey 12 байт -> AES-CCM с ключом
// bindkey[0:6]+8d3d3c97+bindkey[6:]; bindkey 16 байт -> AES-CCM, tag 4 байта).
//
//   - для version <= 3 xiaomi.go:221 требует 16-байтный bindkey, а затем склеивает
//     bindkey[0:6] + 8D 3D 3C 97 + bindkey[6:] = 20 байт (схема рассчитана на 12-байтный
//     ключ) — aes.NewCipher всегда возвращает ошибку;
//   - для version >= 4 расшифровка AES-CCM не реализована (decryptNewPayload — заглушка).
func TestSnapshotXiaomiEncrypted(t *testing.T) {
	const key = "00112233445566778899aabbccddeeff" // 16 байт, hex
	// frame control 0x0258: encrypted | MAC | event | binding; version 3, product 0x013b.
	legacy := "58 02 3b 01 2a 9c3e6a8d7cc4 0d10 06 1a952bf9a63e deadbeef"
	// типичный кадр LYWSD03MMC (product 0x055b) на новой прошивке: version 5, MIC после шифротекста.
	modern := "58 58 5b 05 85 3f191f22e33c 0d10 04 1a952bf9a63e 055b"

	cases := []struct {
		name    string
		hex     string
		bindKey string
	}{
		{"legacy with key", legacy, key},                                                            // synthetic vector
		{"legacy without key", legacy, ""},                                                          // synthetic vector
		{"legacy with invalid hex key", legacy, "nothex"},                                           // synthetic vector
		{"legacy with short key", legacy, "0011"},                                                   // synthetic vector
		{"legacy with long key", legacy, key + "aabbccdd"},                                          // synthetic vector
		{"legacy uppercase key", legacy, "00112233445566778899AABBCCDDEEFF"},                        // synthetic vector
		{"modern with key", modern, key},                                                            // synthetic vector
		{"modern without key", modern, ""},                                                          // synthetic vector
		{"modern invalid hex key", modern, "zz"},                                                    // synthetic vector
		{"encrypted payload shorter than header", "48 02 3b 01 2a 0d 10", key},                      // synthetic vector
		{"encrypted ciphertext truncated", "58 02 3b 01 2a 9c3e6a8d7cc4 0d10 06 1a95", key},         // synthetic vector
		{"encrypted mac truncated", "58 02 3b 01 2a 9c3e6a8d7c 0d10 06 1a952bf9a63e deadbeef", key}, // synthetic vector
		{"encrypted without event flag", "08 02 3b 01 2a 0d10 06 1a952bf9a63e deadbeef", key},       // synthetic vector
		// NOTE: current behaviour (confirmed bug): version берётся из старшего полубайта байта 2
		// (product id), а по спецификации — frctrl >> 12 (байт 1; xiaomi-ble parser.py).
		// Здесь байт 2 = 0x0b -> «version 0» у парсера (legacy-ветка, тот же пустой результат).
		{"version 0 encrypted", "58 02 0b 01 2a 0d10 06 1a952bf9a63e deadbeef", key}, // synthetic vector
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, ParseXiaomiServiceData(mustHex(t, c.hex), c.bindKey, time.Now()), nil)
		})
	}
}

func TestSnapshotXiaomiProductName(t *testing.T) {
	cases := []struct {
		product uint16
		want    string
	}{
		{0x005d, "HHCCPOT002"},
		{0x0098, "HHCCJCY01"},
		{0x01aa, "LYWSDCGQ"},
		{0x0347, "CGG1"},
		{0x0391, "MMC-W505"},
		{0x045b, "LYWSD02"},
		{0x055b, "LYWSD03MMC"},
		{0x1234, "Unknown (0x1234)"},
		{0x0000, "Unknown (0x0000)"},
	}
	for _, c := range cases {
		if got := XiaomiProductName(c.product); got != c.want {
			t.Errorf("XiaomiProductName(0x%04x) = %q, want %q", c.product, got, c.want)
		}
	}
}
