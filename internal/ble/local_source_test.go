package ble

import (
	"context"
	"testing"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

// Без адаптера проверяется только очередь: push → канал, Stop закрывает
// канал, а поздний колбэк после Stop не паникует.
func TestLocalSourceQueue(t *testing.T) {
	l := newLocalSource(&Scanner{})
	ctx := context.Background()

	l.push(ctx, types.Advertisement{Addr: "AA:BB:CC:DD:EE:FF", RSSI: -42})
	select {
	case adv := <-l.Advertisements():
		if adv.SourceID != LocalSourceID || adv.Addr != "AA:BB:CC:DD:EE:FF" || adv.RSSI != -42 {
			t.Errorf("unexpected advertisement %+v", adv)
		}

	case <-time.After(time.Second):
		t.Fatal("advertisement not delivered")
	}

	l.Stop()
	l.Stop() // повторный вызов безопасен
	l.push(ctx, types.Advertisement{Addr: "late"})
	if _, ok := <-l.Advertisements(); ok {
		t.Error("channel still open after Stop")
	}
}

func TestDisabledLocalSourceCanUpdateScanSettings(t *testing.T) {
	enabled := false
	cfg := types.BLEConfig{Enabled: &enabled}
	local, err := NewLocalSource(&cfg, zerolog.Nop())
	if err != nil {
		t.Fatalf("NewLocalSource: %v", err)
	}
	if err := local.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer local.Stop()

	next := types.BLEConfig{Enabled: &enabled, Name: "Hallway adapter", ScanInterval: 12, RestartPause: 7}
	if err := local.UpdateConfig(next); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	status := local.Status()
	if status.Name != "Hallway adapter" || status.BLEEnabled == nil || *status.BLEEnabled ||
		status.ScanInterval != 12 || status.RestartPause != 7 {
		t.Fatalf("local settings not reflected in status: %+v", status)
	}
}

// Stop не должен зависнуть, если колбэк ждёт место в полном буфере.
func TestLocalSourceStopUnblocksFullQueue(t *testing.T) {
	l := newLocalSource(&Scanner{})
	for i := 0; i < localQueueSize; i++ {
		l.push(context.Background(), types.Advertisement{})
	}
	blocked := make(chan struct{})
	go func() {
		defer close(blocked)
		l.push(context.Background(), types.Advertisement{Addr: "blocked"})
	}()

	stopped := make(chan struct{})
	go func() { l.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop hung on full queue")
	}
	<-blocked
}
