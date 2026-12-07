package parser

import (
	"encoding/hex"
	"testing"
	"time"
)

// Реальные пакеты Mi Scale ("MI SCALE2"), снятые сниффером.
func TestParseWeightScaleXiaomi(t *testing.T) {
	cases := []struct {
		hex  string
		want float64
	}{
		{"02fc53b20702180d131a", 107.5},
		{"024c54b20702180d1404", 107.9},
		{"02c454b20702180d131e", 108.5},
		{"02c855b20702180d1329", 109.8},
		{"22c454b20702180d131e", 108.5},
		{"821400b20702180d1418", 0.1},
		{"820000b20702180d1418", 0},
		{"016400", 0.45},
	}

	for _, c := range cases {
		data, err := hex.DecodeString(c.hex)
		if err != nil {
			t.Fatalf("%s: %v", c.hex, err)
		}
		result := parseWeightScale(data, time.Now())
		value, ok := result["weight"]
		if c.want == 0 {
			if ok {
				t.Fatalf("%s: ожидалось отсутствие веса, получено %v", c.hex, value.Value)
			}
			continue
		}
		if !ok {
			t.Fatalf("%s: вес не распознан", c.hex)
		}
		if value.Value.(float64) != c.want {
			t.Fatalf("%s: получено %v, ожидалось %v", c.hex, value.Value, c.want)
		}
		if value.Unit != "kg" || value.Type != "weight" {
			t.Fatalf("%s: unit/type = %q/%q", c.hex, value.Unit, value.Type)
		}
	}
}

// Синтетические пакеты XMTZC05HM (0x181B, 13 байт): проверяют фунты и граничные случаи.
func TestParseBodyCompositionScale(t *testing.T) {
	cases := []struct {
		name         string
		hex          string
		wantWeight   float64 // 0 — веса быть не должно
		wantImpedace int     // 0 — импеданс опубликован как 0 («не измерен»)
	}{
		// кг, стабилизирован, есть импеданс 500 Ом, вес 70.00 кг (raw 14000 = 0x36B0)
		{"stable+impedance", "0222" + "e8070c05" + "0a1e00" + "f401" + "b036", 70.0, 500},
		// стабилизирован, импеданса нет
		{"stable no impedance", "0220" + "e8070c05" + "0a1e00" + "0000" + "b036", 70.0, 0},
		// не стабилизирован
		{"unstable", "0202" + "e8070c05" + "0a1e00" + "f401" + "b036", 0, 0},
		// человек сошёл
		{"removed", "02a2" + "e8070c05" + "0a1e00" + "f401" + "b036", 0, 0},
		// фунты: raw 15432 = 154.32 lb ≈ 70.0 кг
		{"lbs", "0320" + "e8070c05" + "0a1e00" + "0000" + "483c", 70.0, 0},
		// неверная длина
		{"short", "0222e8070c05", 0, 0},
	}

	for _, c := range cases {
		data, err := hex.DecodeString(c.hex)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		result := parseBodyCompositionScale(data, time.Now())

		w, ok := result["weight"]
		if c.wantWeight == 0 {
			if ok {
				t.Fatalf("%s: вес не ожидался, получено %v", c.name, w.Value)
			}
		} else {
			if !ok {
				t.Fatalf("%s: вес не распознан", c.name)
			}
			if got := w.Value.(float64); got != c.wantWeight {
				t.Fatalf("%s: вес %v, ожидалось %v", c.name, got, c.wantWeight)
			}
		}

		imp, ok := result["impedance"]
		if c.wantWeight == 0 {
			if ok {
				t.Fatalf("%s: импеданс не ожидался, получено %v", c.name, imp.Value)
			}
		} else if !ok || imp.Value.(int) != c.wantImpedace {
			t.Fatalf("%s: импеданс %v, ожидалось %d", c.name, imp.Value, c.wantImpedace)
		}
	}
}

// Реальные пакеты XMTZC05HM ("MIBFS"), снятые с работающих весов.
// Часы весов не заведены (год 1970), на разбор это не влияет.
func TestParseBodyCompositionScaleReal(t *testing.T) {
	cases := []struct {
		name       string
		hex        string
		wantWeight float64 // 0 — веса быть не должно
		wantImp    int     // 0 — импеданс опубликован как 0 («не измерен»)
	}{
		// стабилизированный вес, импеданс ещё не измерен (флаг 0x02 не стоит)
		{"stable weight only", "0224b207010907092efeff6c3e", 79.9, 0},
		{"stable weight only 2", "0224b2070109070c210000f032", 65.2, 0},
		// стабилизированный вес и импеданс
		{"stable with impedance", "0226b2070109070b3107027c33", 65.9, 519},
		{"stable with impedance 2", "0226b2070109070c210202f032", 65.2, 514},
		{"stable with impedance 3", "0226b2070109070d130902623e", 79.85, 521},
		// человек сошёл с весов: весы повторяют последний результат
		{"removed", "02a6b2070109070b1108026c3e", 0, 0},
		{"removed 2", "02a6b2070109070d1f0902623e", 0, 0},
		// не стабилизирован
		{"unstable", "0204b2070109070a3800006c3e", 0, 0},
		{"unstable 2", "0204b2070109070b3100007c33", 0, 0},
		// первый пакет после включения: вес 0, не стабилизирован
		{"idle", "0284b207010907022000006e00", 0, 0},
	}

	for _, c := range cases {
		data, err := hex.DecodeString(c.hex)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		result := parseBodyCompositionScale(data, time.Now())

		w, ok := result["weight"]
		if c.wantWeight == 0 {
			if ok {
				t.Fatalf("%s: вес не ожидался, получено %v", c.name, w.Value)
			}
		} else if !ok || w.Value.(float64) != c.wantWeight {
			t.Fatalf("%s: вес %v, ожидалось %v", c.name, w.Value, c.wantWeight)
		}

		imp, ok := result["impedance"]
		if c.wantWeight == 0 {
			if ok {
				t.Fatalf("%s: импеданс не ожидался, получено %v", c.name, imp.Value)
			}
		} else if !ok || imp.Value.(int) != c.wantImp {
			t.Fatalf("%s: импеданс %v, ожидалось %d", c.name, imp.Value, c.wantImp)
		}
	}
}
