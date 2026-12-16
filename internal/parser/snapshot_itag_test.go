package parser

import (
	"testing"

	"github.com/avaksru/ble2homed/pkg/types"
)

// iTAG — брелок, который определяется не по полезной нагрузке, а по локальному
// имени в advertising: точное совпадание с одним из имён из конфига без учёта
// регистра, пробелы по краям обрезаются с обеих сторон.
// Все строки ниже — synthetic vector.
func TestSnapshotITAGDetection(t *testing.T) {
	cases := []struct {
		name      string
		advName   string
		itagNames []string
		want      bool
	}{
		{"nil list", "iTAG", nil, false},
		{"nil list empty name", "", nil, false},
		{"empty name with list", "", []string{"iTAG"}, false},
		{"list with empty entry", "", []string{"", "iTAG"}, false},
		{"empty entry never matches non-empty name", "x", []string{""}, false},
		{"padded on both sides", "  iTAG ", []string{"  itag  "}, true},
		{"tab and newline around name", "\tiTAG\n", []string{"iTAG"}, true},
		{"inner space is not trimmed", "iTAG A", []string{"iTAG"}, false},
		{"dotted lookalike", "i.tag", []string{"iTAG"}, false},
		{"longer name containing itag", "MyiTAG", []string{"iTAG"}, false},
		{"second entry matches", "Key Finder", []string{"iTAG", " key finder "}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			adv := types.Advertisement{Name: c.advName, Addr: "AA:BB:CC:DD:EE:FF"}
			if got := IsITAGAdvertisement(adv, c.itagNames); got != c.want {
				t.Errorf("IsITAGAdvertisement(%q, %q) = %v, want %v", c.advName, c.itagNames, got, c.want)
			}
		})
	}
}
