package parser

import (
	"testing"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

// Снимки разбора весов.
//
//	Weight Scale 0x181D (Mi Scale и совместимые): [flags u8][weight u16 LE];
//	    бит 0 флагов — фунты (x0.01 lb -> кг), иначе килограммы (x0.005 кг)
//	Body Composition 0x181B (Mi Body Composition Scale 2, XMTZC05HM), 13 байт:
//	    [ctrl0][ctrl1][год u16 LE][мес][день][час][мин][сек][impedance u16 LE][weight u16 LE]
//
// Раскладка и реальные пакеты (с работающих весов) согласуются с openScale /
// smartscale_reader (mi_scale2.dart): ctrl0 bit0 — фунты, ctrl1 bit1 — импеданс,
// bit5 — стабилизировано, bit7 — сняты, bit6 — цзини; кг = raw/200.

var (
	ws = from("Weight Scale")
	bs = from("Body Composition Scale")
)

// weightImp — снимок пакета 181B: вес и импеданс (0 — «не измерен»).
func weightImp(kg float64, ohm int) map[string]snapVal {
	return map[string]snapVal{
		"weight":    bs(kg, "kg", "weight"),
		"impedance": bs(ohm, "Ω", "impedance"),
	}
}

func TestSnapshotWeightScale181D(t *testing.T) {
	cases := []struct {
		name string
		hex  string // первые пакеты — реальные, снятые сниффером с Mi Scale ("MI SCALE2")
		want map[string]snapVal
	}{
		{"mi scale 107.5 kg", "02fc53b20702180d131a", one("weight", ws(107.5, "kg", "weight"))},
		{"mi scale 107.9 kg", "024c54b20702180d1404", one("weight", ws(107.9, "kg", "weight"))},
		{"mi scale 108.5 kg", "02c454b20702180d131e", one("weight", ws(108.5, "kg", "weight"))},
		{"mi scale 108.5 kg other flags", "22c454b20702180d131e", one("weight", ws(108.5, "kg", "weight"))},
		{"light weight", "821400b20702180d1418", one("weight", ws(0.1, "kg", "weight"))},
		{"zero weight", "820000b20702180d1418", nil},
		{"pounds", "016400", one("weight", ws(0.45, "kg", "weight"))},
		{"3 bytes only", "000408", one("weight", ws(10.26, "kg", "weight"))}, // synthetic vector
		// NOTE: шаг GATT 0.005 кг; результат округляется до сотых (0.005 -> 0.01).
		// Реальные Mi Scale меряют с шагом 0.05/0.1 кг, так что округление ничего не теряет.
		{"minimum step rounds to 0.01", "020100", one("weight", ws(0.01, "kg", "weight"))}, // synthetic vector
		{"empty", "", nil},       // synthetic vector
		{"1 byte", "02", nil},    // synthetic vector
		{"2 bytes", "0200", nil}, // synthetic vector
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, parseWeightScale(mustHex(t, c.hex), time.Now()), c.want)
		})
	}
}

func TestSnapshotBodyCompositionScale181B(t *testing.T) {
	cases := []struct {
		name string
		hex  string
		want map[string]snapVal
	}{
		// реальные пакеты XMTZC05HM ("MIBFS"), снятые с работающих весов
		{"real stable weight only", "0224b2070109070c210000f032", weightImp(65.2, 0)},
		{"real stable with impedance", "0226b2070109070b3107027c33", weightImp(65.9, 519)},
		{"real stable with impedance 2", "0226b2070109070c210202f032", weightImp(65.2, 514)},
		{"real removed", "02a6b2070109070b1108026c3e", nil},
		{"real unstable", "0204b2070109070a3800006c3e", nil},
		{"real idle", "0284b207010907022000006e00", nil},
		// синтетические пакеты по той же раскладке
		{"stable no impedance flag", "0220e8070c050a1e000000b036", weightImp(70.0, 0)}, // synthetic vector
		{"impedance not measured", "0222e8070c050a1e000000b036", weightImp(70.0, 0)},   // synthetic vector
		{"impedance 0xFFFF", "0422e8070c050a1e00ffffb036", weightImp(70.0, 0)},         // synthetic vector
		{"impedance 500 ohm", "0222e8070c050a1e00f401b036", weightImp(70.0, 500)},      // synthetic vector
		{"pounds unit 0x03", "0320e8070c050a1e000000483c", weightImp(70.0, 0)},         // synthetic vector
		{"kg unit 0x04", "0420e8070c050a1e000000b036", weightImp(70.0, 0)},             // synthetic vector
		// Байт 0 = 0x02 — это килограммы, а не цзини: все реальные пакеты выше
		// (весы в режиме кг) начинаются с 0x02. Цзини задаются битом 6 байта 1 (0x40),
		// по openScale; такой пакет здесь не проверяется (реальных снимков нет).
		{"unit byte 0x02 is kg", "0220e8070c050a1e000000b036", weightImp(70.0, 0)}, // synthetic vector
		{"weight zero", "0222e8070c050a1e00f4010000", nil},                         // synthetic vector
		{"12 bytes", "0222e8070c050a1e000000b0", nil},                              // synthetic vector
		{"14 bytes", "0222e8070c050a1e000000b03600", nil},                          // synthetic vector
		{"empty", "", nil}, // synthetic vector
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, parseBodyCompositionScale(mustHex(t, c.hex), time.Now()), c.want)
		})
	}
}

func TestSnapshotWeightDispatch(t *testing.T) {
	// Разбор 0x181B пишет debug-лог через глобальный логгер — глушим на время теста.
	level := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.ErrorLevel)
	defer zerolog.SetGlobalLevel(level)

	cases := []struct {
		name string
		hex  string
		want map[string]snapVal
	}{
		{"181d", "02fc53b20702180d131a", one("weight", ws(107.5, "kg", "weight"))},
		{"181b", "0226b2070109070b3107027c33", weightImp(65.9, 519)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertSnapshot(t, ParseBLEDataWithBindKey(serviceAdv(c.name, c.hex), &types.BLEConfig{}, nil), c.want)
		})
	}
}
