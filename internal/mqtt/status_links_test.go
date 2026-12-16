package mqtt

import (
	"testing"

	"github.com/avaksru/ble2homed/pkg/types"
)

func TestLinkSignatureIgnoresRSSI(t *testing.T) {
	devices := []types.BleStatusDevice{
		{ID: "a", Links: map[string]int{"local": -70, "proxy": -80}},
		{ID: "b"},
	}
	sig := linkSignature(devices)
	if sig[0].Links["local"] != 0 || sig[0].Links["proxy"] != 0 || len(sig[0].Links) != 2 {
		t.Errorf("signature links = %v", sig[0].Links)
	}
	if sig[1].Links != nil {
		t.Errorf("a device without links got %v", sig[1].Links)
	}
	if devices[0].Links["local"] != -70 {
		t.Error("linkSignature changed the published links")
	}
}
