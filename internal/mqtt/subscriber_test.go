package mqtt

import (
	"testing"
)

func TestBleCommandIdentifier(t *testing.T) {
	tests := []struct {
		name string
		cmd  bleCommand
		want string
	}{
		{"device", bleCommand{Device: "A4:C1:38:00:00:01"}, "A4:C1:38:00:00:01"},
		{"address", bleCommand{ID: "A4:C1:38:00:00:02"}, "A4:C1:38:00:00:02"},
		{"id alias", bleCommand{IDAlias: "A4:C1:38:00:00:03"}, "A4:C1:38:00:00:03"},
		{"data address", bleCommand{Data: map[string]interface{}{"address": "A4:C1:38:00:00:04"}}, "A4:C1:38:00:00:04"},
		{"data id", bleCommand{Data: map[string]interface{}{"id": "A4:C1:38:00:00:05"}}, "A4:C1:38:00:00:05"},
		{"data device", bleCommand{Data: map[string]interface{}{"device": "A4:C1:38:00:00:06"}}, "A4:C1:38:00:00:06"},
		{"empty", bleCommand{}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cmd.Identifier(); got != tt.want {
				t.Fatalf("Identifier() = %q, want %q", got, tt.want)
			}
		})
	}
}