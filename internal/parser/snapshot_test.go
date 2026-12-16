package parser

import (
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
)

// Вспомогательные конструкции для snapshot-тестов (файлы snapshot_*_test.go).
//
// Эти тесты фиксируют ТЕКУЩЕЕ поведение парсеров перед рефакторингом: для
// каждого значения сверяются ключ, значение вместе с его Go-типом, Unit, Type
// и Source. Странные места помечены комментарием "NOTE: current behaviour" —
// это не одобрение, а констатация: при намеренном изменении поведения
// соответствующий снимок нужно обновить осознанно.

// snapVal — ожидаемое значение из map[string]types.ParsedValue.
type snapVal struct {
	value  interface{}
	unit   string
	typ    string
	source string
}

// from возвращает конструктор снимка значения с заданным источником
// (пустой unit — значение без единицы измерения).
func from(source string) func(value interface{}, unit, typ string) snapVal {
	return func(value interface{}, unit, typ string) snapVal {
		return snapVal{value: value, unit: unit, typ: typ, source: source}
	}
}

// one — снимок ровно с одним значением.
func one(key string, v snapVal) map[string]snapVal {
	return map[string]snapVal{key: v}
}

// mergeSnap объединяет снимки в один (при совпадении ключей выигрывает поздний).
func mergeSnap(maps ...map[string]snapVal) map[string]snapVal {
	merged := map[string]snapVal{}
	for _, m := range maps {
		for k, v := range m {
			merged[k] = v
		}
	}
	return merged
}

// mfr — снимок сырых manufacturer data (ключ "manufacturer/<company id LE hex>").
func mfr(companyAndData string) map[string]snapVal {
	companyAndData = strings.ToLower(compact(companyAndData))
	return one("manufacturer/"+companyAndData[:4],
		from("manufacturer")(companyAndData, "", "manufacturer"))
}

// withRaw возвращает копию снимка с добавленным ключом "manufacturer/<hex>"
// (сырые manufacturer data); пустой hex — без добавления.
func withRaw(base map[string]snapVal, companyAndData string) map[string]snapVal {
	if companyAndData == "" {
		return mergeSnap(base)
	}
	return mergeSnap(base, mfr(companyAndData))
}

// assertSnapshot сверяет результат парсинга с ожидаемым снимком.
func assertSnapshot(t *testing.T, got map[string]types.ParsedValue, want map[string]snapVal) {
	t.Helper()
	for key, w := range want {
		g, ok := got[key]
		if !ok {
			t.Errorf("нет ключа %q (ожидалось %#v)", key, w.value)
			continue
		}
		if !sameSnapValue(g.Value, w.value) {
			t.Errorf("%s: value = %#v (%T), ожидалось %#v (%T)", key, g.Value, g.Value, w.value, w.value)
		}
		if g.Unit != w.unit {
			t.Errorf("%s: Unit = %q, ожидалось %q", key, g.Unit, w.unit)
		}
		if g.Type != w.typ {
			t.Errorf("%s: Type = %q, ожидалось %q", key, g.Type, w.typ)
		}
		if g.Source != w.source {
			t.Errorf("%s: Source = %q, ожидалось %q", key, g.Source, w.source)
		}
		if g.Timestamp.IsZero() {
			t.Errorf("%s: Timestamp не заполнен", key)
		}
	}
	for key, g := range got {
		if _, ok := want[key]; !ok {
			t.Errorf("лишний ключ %q = %#v", key, g)
		}
	}
}

// sameSnapValue сравнивает значения строго, включая Go-тип; время — по моменту
// и текстовому представлению (DeepEqual для time.Time зависит от внутреннего
// представления и монотонных часов).
func sameSnapValue(a, b interface{}) bool {
	if ta, ok := a.(time.Time); ok {
		tb, ok := b.(time.Time)
		return ok && ta.Equal(tb) && ta.String() == tb.String()
	}
	return reflect.DeepEqual(a, b)
}

// compact убирает пробелы из hex-строки (пробелы в таблицах — границы полей кадра).
func compact(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' {
			return -1
		}
		return r
	}, s)
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	data, err := hex.DecodeString(compact(s))
	if err != nil {
		t.Fatalf("некорректный hex %q: %v", s, err)
	}
	return data
}

// mustHex2 — как mustHex, но без *testing.T (для конструкторов advertisement).
func mustHex2(s string) []byte {
	data, err := hex.DecodeString(compact(s))
	if err != nil {
		panic("snapshot test: некорректный hex " + s)
	}
	return data
}

// advUUID возвращает UUID service data в том виде, в каком его формирует
// сканер (tinygo.org/x/bluetooth UUID.String() для 16-битного UUID):
// "FE95" -> "0000fe95-0000-1000-8000-00805f9b34fb".
func advUUID(short string) string {
	return "0000" + strings.ToLower(short) + "-0000-1000-8000-00805f9b34fb"
}

// shortAdv строит advertisement с одним service data, UUID задан как есть.
func shortAdv(uuid, dataHex string) types.Advertisement {
	return types.Advertisement{ServiceData: []types.ServiceData{
		{UUID: uuid, Data: mustHex2(dataHex)},
	}}
}

// serviceAdv строит advertisement с одним service data, UUID — в форме сканера.
func serviceAdv(shortUUID, dataHex string) types.Advertisement {
	return shortAdv(advUUID(shortUUID), dataHex)
}

// mfrAdv строит advertisement с manufacturer data.
func mfrAdv(dataHex string) types.Advertisement {
	return types.Advertisement{Manufacturer: mustHex2(dataHex)}
}
