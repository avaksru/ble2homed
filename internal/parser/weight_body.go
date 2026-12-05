package parser

import (
	"encoding/binary"
	"math"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
)

// parseBodyCompositionScale разбирает service data Mi Body Composition Scale 2
// (XMTZC05HM, имя "MIBFS"), UUID сервиса 0x181B, 13 байт:
//
//	[0]      единицы: 0x03 — фунты, иначе кг/цзинь
//	[1]      флаги: bit1 (0x02) — есть импеданс, bit5 (0x20) — вес стабилизирован,
//	         bit7 (0x80) — человек сошёл с весов
//	[2..3]   год (uint16 LE)
//	[4..8]   месяц, день, час, минута, секунда
//	[9..10]  импеданс, Ом (uint16 LE)
//	[11..12] вес (uint16 LE): кг = raw/200, фунты = raw/100
//
// Публикуются только стабилизированные измерения: пока человек встаёт на весы,
// они шлют промежуточные значения. Импеданс 0 означает «не измерен».
func parseBodyCompositionScale(data []byte, now time.Time) map[string]types.ParsedValue {
	result := make(map[string]types.ParsedValue)

	if len(data) != 13 {
		return result
	}

	unit, ctrl := data[0], data[1]
	hasImpedance := ctrl&0x02 != 0
	stabilized := ctrl&0x20 != 0
	removed := ctrl&0x80 != 0

	if !stabilized || removed {
		return result
	}

	raw := binary.LittleEndian.Uint16(data[11:13])
	if raw == 0 {
		return result
	}

	var kilograms float64
	if unit == 0x03 {
		kilograms = float64(raw) / 100 * 0.45359237
	} else {
		kilograms = float64(raw) / 200
	}

	result["weight"] = types.ParsedValue{
		Value:     math.Round(kilograms*100) / 100,
		Unit:      "kg",
		Type:      "weight",
		Source:    "Body Composition Scale",
		Timestamp: now,
	}

	// Импеданс публикуется всегда вместе с весом. Если валидного значения нет
	// (человек в обуви или импеданс ещё не измерен), публикуем 0, чтобы в HOMEd
	// не оставалось значение предыдущего человека.
	impedance := 0
	if rawImp := binary.LittleEndian.Uint16(data[9:11]); hasImpedance && rawImp != 0 && rawImp != 0xFFFF {
		impedance = int(rawImp)
	}
	result["impedance"] = types.ParsedValue{
		Value:     impedance,
		Unit:      "Ω",
		Type:      "impedance",
		Source:    "Body Composition Scale",
		Timestamp: now,
	}

	return result
}
