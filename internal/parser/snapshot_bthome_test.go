package parser

import (
	"testing"
	"time"
)

// Источник байтов: BTHome v2, https://bthome.io/format — примеры объектов
// взяты из официальной спецификации (нешифрованные кадры, little-endian).
// Первый байт 0x40 = версия 2, без шифрования, без MAC.

var bt = from("BTHome v2")

// Каждый тип объекта BTHome v2: пример из спецификации -> ожидаемый снимок.
func TestSnapshotBTHomeObjects(t *testing.T) {
	cases := []struct {
		name string
		obj  string // hex: id объекта + данные (пример из bthome.io/format)
		want map[string]snapVal
	}{
		{"packet id", "00 2B", one("packet_id", bt(float64(43), "", "packet_id"))},
		{"battery", "01 61", one("battery", bt(97, "%", "battery"))},
		{"temperature", "02 CA09", one("temp", bt(25.06, "°C", "temp"))},
		{"humidity", "03 BF13", one("humidity", bt(50.55, "%", "humidity"))},
		{"pressure", "04 138A01", one("pressure", bt(1008.83, "hPa", "pressure"))},
		{"illuminance", "05 138A14", one("illuminance", bt(13460.67, "lx", "illuminance"))},
		{"mass kg", "06 5E1F", one("weight", bt(80.3, "kg", "weight"))},
		{"mass lb", "07 3E1D", one("weight_lb", bt(74.86, "lb", "weight"))},
		{"dew point", "08 CA06", one("dew_point", bt(17.38, "°C", "dew_point"))},
		{"count u8", "09 60", one("count", bt(float64(96), "", "count"))},
		{"energy u24", "0A 138A14", one("energy", bt(1346.067, "kWh", "energy"))},
		{"power u24", "0B 021B00", one("power", bt(69.14, "W", "power"))},
		{"voltage", "0C 020C", one("voltage", bt(3.074, "V", "voltage"))},
		{"pm2.5", "0D 120C", one("pm2_5", bt(float64(3090), "µg/m³", "pm2.5"))},
		{"pm10", "0E 021C", one("pm10", bt(float64(7170), "µg/m³", "pm10"))},
		{"generic boolean", "0F 01", one("generic", bt(true, "", "binary"))},
		{"power binary", "10 01", one("power_binary", bt(true, "", "binary"))},
		{"opening", "11 00", one("opening", bt(false, "", "binary"))},
		{"co2", "12 E204", one("co2", bt(float64(1250), "ppm", "co2"))},
		{"tvoc", "13 3301", one("tvoc", bt(float64(307), "µg/m³", "tvoc"))},
		{"moisture", "14 020C", one("moisture", bt(30.74, "%", "moisture"))},
		{"battery binary", "15 01", one("battery_binary", bt(true, "", "binary"))},
		{"battery charging", "16 01", one("battery_charging", bt(true, "", "binary"))},
		{"carbon monoxide", "17 00", one("co_binary", bt(false, "", "binary"))},
		{"cold", "18 01", one("cold", bt(true, "", "binary"))},
		{"connectivity", "19 00", one("connectivity", bt(false, "", "binary"))},
		{"door", "1A 00", one("door", bt(false, "", "binary"))},
		{"garage door", "1B 01", one("garage_door", bt(true, "", "binary"))},
		{"gas", "1C 01", one("gas_binary", bt(true, "", "binary"))},
		{"heat", "1D 00", one("heat", bt(false, "", "binary"))},
		{"light", "1E 01", one("light_binary", bt(true, "", "binary"))},
		{"lock", "1F 01", one("lock", bt(true, "", "binary"))},
		{"moisture binary", "20 01", one("moisture_binary", bt(true, "", "binary"))},
		{"motion", "21 00", one("motion", bt(false, "", "binary"))},
		{"moving", "22 01", one("moving", bt(true, "", "binary"))},
		{"occupancy", "23 01", one("occupancy", bt(true, "", "binary"))},
		{"plug", "24 00", one("plug", bt(false, "", "binary"))},
		{"presence", "25 00", one("presence", bt(false, "", "binary"))},
		{"problem", "26 01", one("problem", bt(true, "", "binary"))},
		{"running", "27 01", one("running", bt(true, "", "binary"))},
		{"safety", "28 00", one("safety", bt(false, "", "binary"))},
		{"smoke", "29 01", one("smoke", bt(true, "", "binary"))},
		{"sound", "2A 00", one("sound", bt(false, "", "binary"))},
		{"tamper", "2B 00", one("tamper", bt(false, "", "binary"))},
		{"vibration", "2C 01", one("vibration", bt(true, "", "binary"))},
		{"window", "2D 01", one("window", bt(true, "", "binary"))},
		{"humidity u8", "2E 23", one("humidity", bt(float64(35), "%", "humidity"))},
		{"moisture u8", "2F 23", one("moisture", bt(float64(35), "%", "moisture"))},
		{"button event", "3A 01", one("button_event", bt("press", "", "event"))},
		{"command event", "3B 010305", one("command_event", bt("step up 5 steps", "", "event"))},
		{"dimmer event", "3C 0103", one("dimmer_event", bt("rotate left 3 steps", "", "event"))},
		{"count u16", "3D 0960", one("count", bt(float64(24585), "", "count"))},
		{"count u32", "3E 2A2C0960", one("count", bt(float64(1611213866), "", "count"))},
		{"rotation", "3F 020C", one("rotation", bt(307.4, "°", "rotation"))},
		{"distance mm", "40 0C00", one("distance", bt(float64(12), "mm", "distance"))},
		{"distance m", "41 4E00", one("distance", bt(7.8, "m", "distance"))},
		{"duration", "42 4E3400", one("duration", bt(13.39, "s", "duration"))},
		{"current", "43 4E34", one("current", bt(13.39, "A", "current"))},
		{"speed", "44 4E34", one("speed", bt(133.9, "m/s", "speed"))},
		{"temperature x0.1", "45 1101", one("temp", bt(27.3, "°C", "temp"))},
		{"uv index", "46 32", one("uv_index", bt(5.0, "", "uv_index"))},
		{"volume L", "47 8756", one("volume", bt(2215.1, "L", "volume"))},
		{"volume mL", "48 DC87", one("volume", bt(float64(34780), "mL", "volume"))},
		{"volume flow rate", "49 DC87", one("volume_flow_rate", bt(34.78, "m3/hr", "volume_flow_rate"))},
		{"voltage x0.1", "4A 020C", one("voltage", bt(307.4, "V", "voltage"))},
		{"gas u24", "4B 138A14", one("gas", bt(1346.067, "m3", "gas"))},
		{"gas u32", "4C 41018A01", one("gas", bt(25821.505, "m3", "gas"))},
		{"energy u32", "4D 12138A14", one("energy", bt(344593.17, "kWh", "energy"))},
		{"volume u32", "4E 87562A01", one("volume", bt(19551.879, "L", "volume"))},
		{"water", "4F 87562A01", one("water", bt(19551.879, "L", "water"))},
		{"timestamp", "50 5D396164", one("timestamp", bt(time.Date(2023, 5, 14, 19, 41, 17, 0, time.UTC), "", "timestamp"))},
		{"acceleration", "51 8756", one("acceleration", bt(22.151, "m/s²", "acceleration"))},
		{"gyroscope", "52 8756", one("gyroscope", bt(22.151, "°/s", "gyroscope"))},
		{"text", "53 0C 48656C6C6F20576F726C6421", one("text", bt("Hello World!", "", "text"))},
		{"raw", "54 0C 48656C6C6F20576F726C6421", one("raw", bt("48656c6c6f20576f726c6421", "", "raw"))},
		{"volume storage", "55 87562A01", one("volume_storage", bt(19551.879, "L", "volume_storage"))},
		{"conductivity", "56 E803", one("conductivity", bt(float64(1000), "µS/cm", "conductivity"))},
		{"temperature s8", "57 EA", one("temp", bt(float64(-22), "°C", "temp"))},
		{"temperature x0.35", "58 EA", one("temp", bt(-7.7, "°C", "temp"))},
		{"count s8", "59 EA", one("count", bt(float64(-22), "", "count"))},
		{"count s16", "5A EAEA", one("count", bt(float64(-5398), "", "count"))},
		{"count s32", "5B EA0234EA", one("count", bt(float64(-365690134), "", "count"))},
		{"power s32", "5C 02FBFFFF", one("power", bt(-12.78, "W", "power"))},
		{"current s16", "5D 02EA", one("current", bt(-5.63, "A", "current"))},
		{"direction", "5E 9F8C", one("direction", bt(359.99, "°", "direction"))},
		{"precipitation", "5F A00F", one("precipitation", bt(400.0, "mm", "precipitation"))},
		{"channel", "60 01", one("channel", bt(float64(1), "", "channel"))},
		{"rotational speed", "61 AC0D", one("rotational_speed", bt(float64(3500), "rpm", "rotational_speed"))},
		{"speed s32", "62 4099DFFF", one("speed", bt(-2.123456, "m/s", "speed"))},
		{"acceleration s32", "63 0057D0FF", one("acceleration", bt(-3.123456, "m/s²", "acceleration"))},
		{"light level", "64 02", one("light_level", bt(float64(2), "", "light_level"))},
		{"settings revision", "65 03", one("settings_revision", bt(float64(3), "", "settings_revision"))},
		{"frequency", "66 8A13", one("frequency", bt(50.02, "Hz", "frequency"))},
		{"progress", "67 41", one("progress", bt(float64(65), "%", "progress"))},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			data := mustHex(t, "40 "+c.obj)
			assertSnapshot(t, parseBTHomeData(data, time.Now()), c.want)
		})
	}
}

// Объекты, которых нет в таблице примеров спецификации, и особенности
// представления значений (типы Go), которые видит издатель.
func TestSnapshotBTHomeValueTypes(t *testing.T) {
	cases := []struct {
		name string
		obj  string
		want map[string]snapVal
	}{
		// NOTE: current behaviour: battery приходит как int, binary — как bool,
		// все остальные числа (включая целочисленные и знаковые) — как float64.
		{"battery is int", "01 64", one("battery", bt(100, "%", "battery"))},                           // synthetic vector
		{"packet id is float64", "00 00", one("packet_id", bt(float64(0), "", "packet_id"))},           // synthetic vector
		{"binary is bool", "21 01", one("motion", bt(true, "", "binary"))},                             // synthetic vector
		{"negative temperature", "02 DAFD", one("temp", bt(-5.5, "°C", "temp"))},                       // synthetic vector
		{"temperature x0.35 positive", "58 02", one("temp", bt(0.7, "°C", "temp"))},                    // synthetic vector
		{"device type id", "F0 0100", one("device_type_id", bt(float64(1), "", "device_info"))},        // synthetic vector
		{"firmware 4 bytes", "F1 00010204", one("firmware_version", bt("4.2.1.0", "", "device_info"))}, // synthetic vector
		{"firmware 3 bytes", "F2 000106", one("firmware_version", bt("6.1.0", "", "device_info"))},     // synthetic vector
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, parseBTHomeData(mustHex(t, "40 "+c.obj), time.Now()), c.want)
		})
	}
}

// Составные кадры и особенности текущего разбора.
func TestSnapshotBTHomeFrames(t *testing.T) {
	cases := []struct {
		name string
		hex  string
		want map[string]snapVal
	}{
		{
			// Кадр из примера bthome.io/format (без ADV-заголовков).
			name: "spec example D2FC 40 02C409 03BF13",
			hex:  "40 02 C409 03 BF13", // synthetic vector
			want: map[string]snapVal{
				"temp":     bt(25.0, "°C", "temp"),
				"humidity": bt(50.55, "%", "humidity"),
			},
		},
		{
			// Типичный кадр сенсора: packet id, battery, temp, humidity, voltage.
			name: "packet id battery temp humidity voltage",
			hex:  "40 00 07 01 36 02 7809 03 6215 0C 4D0A", // synthetic vector
			want: map[string]snapVal{
				"packet_id": bt(float64(7), "", "packet_id"),
				"battery":   bt(54, "%", "battery"),
				"temp":      bt(24.24, "°C", "temp"),
				"humidity":  bt(54.74, "%", "humidity"),
				"voltage":   bt(2.637, "V", "voltage"),
			},
		},
		{
			name: "repeated keys get _2 _3",
			hex:  "40 02 CA09 02 D409 02 1E0A", // synthetic vector
			want: map[string]snapVal{
				"temp":   bt(25.06, "°C", "temp"),
				"temp_2": bt(25.16, "°C", "temp"),
				"temp_3": bt(25.9, "°C", "temp"),
			},
		},
		{
			// NOTE: current behaviour: объекты с разными id, но одним ключом (0x03 и 0x2E),
			// тоже получают суффикс _2.
			name: "humidity u16 and u8 in one packet",
			hex:  "40 03 BF13 2E 23", // synthetic vector
			want: map[string]snapVal{
				"humidity":   bt(50.55, "%", "humidity"),
				"humidity_2": bt(float64(35), "%", "humidity"),
			},
		},
		{
			// Бит 1 (зарезервирован в спецификации) трактуется как флаг MAC:
			// 6 байт пропускаются и не публикуются.
			name: "mac flag",
			hex:  "42 010203040506 02 CA09", // synthetic vector
			want: one("temp", bt(25.06, "°C", "temp")),
		},
		{
			// NOTE: current behaviour: биты 2 (trigger based device) и 3 игнорируются.
			name: "trigger based device flag",
			hex:  "44 02 CA09", // synthetic vector
			want: one("temp", bt(25.06, "°C", "temp")),
		},
		{
			name: "binary any nonzero is true",
			hex:  "40 21 02 1A FF", // synthetic vector
			want: map[string]snapVal{
				"motion": bt(true, "", "binary"),
				"door":   bt(true, "", "binary"),
			},
		},
		{
			name: "button events",
			hex:  "40 3A 01 3A 02 3A 03 3A 04 3A 05 3A 06 3A 80 3A 81", // synthetic vector
			want: map[string]snapVal{
				"button_event":   bt("press", "", "event"),
				"button_event_2": bt("double_press", "", "event"),
				"button_event_3": bt("triple_press", "", "event"),
				"button_event_4": bt("long_press", "", "event"),
				"button_event_5": bt("long_double_press", "", "event"),
				"button_event_6": bt("long_triple_press", "", "event"),
				"button_event_7": bt("hold_press", "", "event"),
				"button_event_8": bt("hold_release", "", "event"),
			},
		},
		{
			// Пример из спецификации: событие 0x00 не публикуется, но место занимает.
			name: "button event none 3A003A01",
			hex:  "40 3A 00 3A 01", // synthetic vector
			want: one("button_event", bt("press", "", "event")),
		},
		{
			// NOTE: current behaviour: неизвестный id button-события публикуется как hex.
			name: "button unknown event id",
			hex:  "40 3A 7F", // synthetic vector
			want: one("button_event", bt("button event 0x7f", "", "event")),
		},
		{
			name: "command events",
			hex:  "40 3B 0000 3B 0001 3B 0002 3B 010305 3B 010405", // synthetic vector
			want: map[string]snapVal{
				"command_event":   bt("off", "", "event"),
				"command_event_2": bt("on", "", "event"),
				"command_event_3": bt("toggle", "", "event"),
				"command_event_4": bt("step up 5 steps", "", "event"),
				"command_event_5": bt("step down 5 steps", "", "event"),
			},
		},
		{
			name: "command edge cases",
			hex:  "40 3B 010300 3B 020301 02 3B 027F0102 3B 210305", // synthetic vector
			want: map[string]snapVal{
				// NOTE: current behaviour: 0 шагов -> "0 steps".
				"command_event": bt("step up 0 steps", "", "event"),
				// NOTE: current behaviour: лишние аргументы игнорируются.
				"command_event_2": bt("step up 1 step", "", "event"),
				// NOTE: current behaviour: неизвестный opcode публикуется с аргументами в hex.
				"command_event_3": bt("command 0x7f (0102)", "", "event"),
				// Старшие 3 бита байта длины (зарезервированы) маскируются.
				"command_event_4": bt("step up 5 steps", "", "event"),
			},
		},
		{
			name: "dimmer events",
			hex:  "40 3C 0103 3C 020A 3C 0305", // synthetic vector
			want: map[string]snapVal{
				"dimmer_event":   bt("rotate left 3 steps", "", "event"),
				"dimmer_event_2": bt("rotate right 10 steps", "", "event"),
				// NOTE: current behaviour: для неизвестного направления величина шага теряется.
				"dimmer_event_3": bt("dimmer event 0x03", "", "event"),
			},
		},
		{
			// Пример из спецификации: событие 0x00 не публикуется.
			name: "dimmer none 3C0000",
			hex:  "40 3C 0000 3C 0103", // synthetic vector
			want: one("dimmer_event", bt("rotate left 3 steps", "", "event")),
		},
		{
			name: "text raw and device info",
			hex:  "40 53 05 68656C6C6F 54 03 010203 F0 2C01 F1 01050A00", // synthetic vector
			want: map[string]snapVal{
				"text":             bt("hello", "", "text"),
				"raw":              bt("010203", "", "raw"),
				"device_type_id":   bt(float64(300), "", "device_info"),
				"firmware_version": bt("0.10.5.1", "", "device_info"),
			},
		},
		{
			name: "empty text and empty raw",
			hex:  "40 53 00 54 00", // synthetic vector
			want: map[string]snapVal{
				"text": bt("", "", "text"),
				"raw":  bt("", "", "raw"),
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, parseBTHomeData(mustHex(t, c.hex), time.Now()), c.want)
		})
	}
}

// Негативные случаи: пустой, обрезанный, зашифрованный, неверная версия.
func TestSnapshotBTHomeRejected(t *testing.T) {
	cases := []struct {
		name string
		hex  string
		want map[string]snapVal // nil — ожидается пустой результат
	}{
		{"empty", "", nil},         // synthetic vector
		{"header only", "40", nil}, // synthetic vector
		// NOTE: current behaviour: шифрованные кадры (бит 0) не расшифровываются, а игнорируются.
		{"encrypted", "41 00 2B 02 CA09", nil},                 // synthetic vector
		{"encrypted with mac", "43 010203040506 02 CA09", nil}, // synthetic vector
		{"version 1", "20 01 63", nil},                         // synthetic vector
		{"version 3", "60 02 CA09", nil},                       // synthetic vector
		{"version 4", "80 02 CA09", nil},                       // synthetic vector
		{"version 0", "00 02 CA09", nil},                       // synthetic vector
		{"unknown object id", "40 FF 01", nil},                 // synthetic vector
		{"unknown object id after values keeps them", "40 02 CA09 FF 01 63", one("temp", bt(25.06, "°C", "temp"))}, // synthetic vector
		{"truncated object", "40 02 C4", nil}, // synthetic vector
		{"truncated last object keeps earlier", "40 02 CA09 0C BD", one("temp", bt(25.06, "°C", "temp"))}, // synthetic vector
		{"object id without data", "40 02 CA09 01", one("temp", bt(25.06, "°C", "temp"))},                 // synthetic vector
		{"text without length", "40 53", nil},                                                             // synthetic vector
		{"text length beyond packet", "40 53 05 6162", nil},                                               // synthetic vector
		{"text invalid utf8", "40 53 02 FFFF", nil},                                                       // synthetic vector
		{"raw without length", "40 54", nil},                                                              // synthetic vector
		{"raw length beyond packet", "40 54 03 0102", nil},                                                // synthetic vector
		{"command without length", "40 3B", nil},                                                          // synthetic vector
		{"command length beyond packet", "40 3B 05 03", nil},                                              // synthetic vector
		{"button without id", "40 3A", nil},                                                               // synthetic vector
		{"dimmer truncated", "40 3C 01", nil},                                                             // synthetic vector
		{"mac flag but no mac", "42 01", nil},                                                             // synthetic vector
		{"mac flag with mac only", "42 010203040506", nil},                                                // synthetic vector
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, parseBTHomeData(mustHex(t, c.hex), time.Now()), c.want)
		})
	}
}
