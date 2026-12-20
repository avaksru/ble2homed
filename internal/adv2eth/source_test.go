package adv2eth

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

type shortReader struct {
	reader *bytes.Reader
	max    int
}

func (r shortReader) Read(p []byte) (int, error) {
	if len(p) > r.max {
		p = p[:r.max]
	}
	return r.reader.Read(p)
}

func TestReadAdvertisement(t *testing.T) {
	raw := []byte{0x02, 0x01, 0x06, 0x07, 0x16, 0xd2, 0xfc, 0x40, 0x02, 0xca, 0x09}
	frame := []byte{
		byte(len(raw)), 0x10, 0x33, 0xc5,
		0x70, 0x58, 0x56, 0x38, 0xc1, 0xa4,
	}
	frame = append(frame, raw...)

	adv, err := readAdvertisement(shortReader{reader: bytes.NewReader(frame), max: 1}, "adv2eth-lab")
	if err != nil {
		t.Fatal(err)
	}
	if adv.Addr != "A4:C1:38:56:58:70" {
		t.Errorf("address = %q", adv.Addr)
	}
	if adv.RSSI != -59 {
		t.Errorf("RSSI = %d, want -59", adv.RSSI)
	}
	if adv.AddrType != types.AddrRandom {
		t.Errorf("address type = %d, want random", adv.AddrType)
	}
	if adv.SourceID != "adv2eth-lab" {
		t.Errorf("source ID = %q", adv.SourceID)
	}
	if !bytes.Equal(adv.Raw, raw) {
		t.Errorf("raw data = %x, want %x", adv.Raw, raw)
	}
	if adv.Time.IsZero() {
		t.Error("advertisement time was not set")
	}
}

func TestReadAdvertisementTruncatedFrame(t *testing.T) {
	cases := map[string][]byte{
		"length":  nil,
		"header":  {0x01, 0x00},
		"payload": {0x02, 0x00, 0x11, 0xd0, 0, 1, 2, 3, 4, 5, 0xaa},
	}
	for name, frame := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := readAdvertisement(bytes.NewReader(frame), "adv2eth-test")
			if err == nil {
				t.Fatal("expected a truncated-frame error")
			}
			if len(frame) == 0 && !errors.Is(err, io.EOF) {
				t.Errorf("error = %v, want EOF", err)
			}
			if len(frame) > 0 && !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Errorf("error = %v, want unexpected EOF", err)
			}
		})
	}
}

func TestSourceReceivesTCPFrameAndStops(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	_, portText, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	cfg := types.Adv2EthSourceConfig{Host: "127.0.0.1", Port: port, Name: "test"}
	src, err := New(&cfg, zerolog.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := src.Start(ctx); err != nil {
		t.Fatal(err)
	}

	conn, err := listener.Accept()
	if err != nil {
		src.Stop()
		t.Fatal(err)
	}
	raw := []byte{0x02, 0x01, 0x06}
	frame := []byte{byte(len(raw)), 0x00, 0x11, 0xd0, 0x70, 0x58, 0x56, 0x38, 0xc1, 0xa4}
	frame = append(frame, raw...)
	if _, err := conn.Write(frame); err != nil {
		_ = conn.Close()
		src.Stop()
		t.Fatal(err)
	}
	_ = conn.Close()

	select {
	case adv := <-src.Advertisements():
		if adv.Addr != "A4:C1:38:56:58:70" || adv.RSSI != -48 || !bytes.Equal(adv.Raw, raw) {
			t.Errorf("received advertisement = %+v", adv)
		}
		if adv.SourceID != "adv2eth-test" {
			t.Errorf("source ID = %q", adv.SourceID)
		}
	case <-time.After(2 * time.Second):
		src.Stop()
		t.Fatal("timed out waiting for advertisement")
	}

	src.Stop()
	if _, ok := <-src.Advertisements(); ok {
		t.Fatal("advertisement channel should be closed after Stop")
	}
}
