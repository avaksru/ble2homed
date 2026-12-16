package source

import (
	"context"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/avaksru/ble2homed/internal/parser"
	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

// fakeSource — источник, который отдаёт заранее заданные рекламы.
type fakeSource struct {
	ch chan types.Advertisement
}

func newFake(advs ...types.Advertisement) *fakeSource {
	f := &fakeSource{ch: make(chan types.Advertisement, len(advs))}
	for _, a := range advs {
		f.ch <- a
	}
	return f
}

func (f *fakeSource) ID() string                                 { return "fake" }
func (f *fakeSource) Start(context.Context) error                { return nil }
func (f *fakeSource) Stop()                                      { close(f.ch) }
func (f *fakeSource) Advertisements() <-chan types.Advertisement { return f.ch }

var _ Source = (*fakeSource)(nil)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// collect прогоняет src через Run до закрытия канала и возвращает всё, что
// получил обработчик.
func collect(t *testing.T, src Source) []types.Advertisement {
	t.Helper()
	var got []types.Advertisement
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(context.Background(), src, zerolog.Nop(), func(a types.Advertisement) { got = append(got, a) })
	}()
	src.Stop()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after the source channel was closed")
	}
	return got
}

func TestRunDeliversInOrderAndStopsOnClose(t *testing.T) {
	in := []types.Advertisement{
		{Addr: "AA:AA:AA:AA:AA:01", RSSI: -50, SourceID: "fake"},
		{Addr: "AA:AA:AA:AA:AA:02", RSSI: -60, SourceID: "fake"},
	}
	got := collect(t, newFake(in...))
	if !reflect.DeepEqual(got, in) {
		t.Errorf("got %+v, want %+v", got, in)
	}
}

func TestRunStopsOnContextCancel(t *testing.T) {
	src := &fakeSource{ch: make(chan types.Advertisement)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(ctx, src, zerolog.Nop(), func(types.Advertisement) {})
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after ctx cancel")
	}
}

func TestRunRecoversFromHandlerPanic(t *testing.T) {
	src := newFake(types.Advertisement{Addr: "1"}, types.Advertisement{Addr: "2"})
	var seen []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(context.Background(), src, zerolog.Nop(), func(a types.Advertisement) {
			seen = append(seen, a.Addr)
			if a.Addr == "1" {
				panic("boom")
			}
		})
	}()
	src.Stop()
	<-done
	if !reflect.DeepEqual(seen, []string{"1", "2"}) {
		t.Errorf("seen = %v, want [1 2]", seen)
	}
}

// Реклама с сырым AD должна дать парсерам то же, что та же реклама в виде,
// который LocalSource получает от tinygo/BlueZ.
func TestRunRawMatchesParsedFields(t *testing.T) {
	cases := []struct {
		name   string
		parsed types.Advertisement
		raw    string
	}{
		{
			name: "BTHome v2 (pvvx)",
			parsed: types.Advertisement{
				Addr: "A4:C1:38:00:00:01", RSSI: -70, Name: "ATC_1234",
				ServiceData: []types.ServiceData{{
					UUID: "0000fcd2-0000-1000-8000-00805f9b34fb",
					Data: mustHex(t, "4000a10164 02ca09 03bf13"),
				}},
			},
			raw: "020106 0e16d2fc4000a1016402ca0903bf13 0909 4154435f31323334",
		},
		{
			name: "iBeacon",
			parsed: types.Advertisement{
				Addr: "C3:00:00:00:00:02", RSSI: -65,
				Manufacturer: mustHex(t, "4c000215 fda50693a4e24fb1afcfc6eb07647825 2711 4cb9 c5"),
			},
			raw: "020106 1aff4c000215fda50693a4e24fb1afcfc6eb0764782527114cb9c5",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rawAdv := types.Advertisement{Addr: c.parsed.Addr, RSSI: c.parsed.RSSI, Raw: mustHex(t, c.raw)}
			got := collect(t, newFake(c.parsed, rawAdv))
			if len(got) != 2 {
				t.Fatalf("got %d advertisements", len(got))
			}
			cfg := &types.BLEConfig{}
			want := stripTimestamps(parser.ParseBLEData(got[0], cfg))
			fromRaw := stripTimestamps(parser.ParseBLEData(got[1], cfg))
			if len(want) == 0 {
				t.Fatal("parsed-field vector produced no values; test vector is wrong")
			}
			if !reflect.DeepEqual(fromRaw, want) {
				t.Errorf("raw:    %+v\nparsed: %+v", fromRaw, want)
			}
			if got[1].Name != c.parsed.Name {
				t.Errorf("Name = %q, want %q", got[1].Name, c.parsed.Name)
			}
		})
	}
}

func stripTimestamps(m map[string]types.ParsedValue) map[string]types.ParsedValue {
	for k, v := range m {
		v.Timestamp = time.Time{}
		m[k] = v
	}
	return m
}
