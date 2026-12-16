package esphome

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"testing"
	"testing/iotest"
)

// mustHex decodes a hex string with optional spaces; it panics on bad input.
func mustHex(s string) []byte {
	var buf []byte
	hi := -1
	for _, c := range []byte(s) {
		var d byte
		switch {
		case c >= '0' && c <= '9':
			d = c - '0'
		case c >= 'a' && c <= 'f':
			d = c - 'a' + 10
		case c == ' ':
			continue
		default:
			panic("bad hex " + s)
		}
		if hi < 0 {
			hi = int(d)
		} else {
			buf = append(buf, byte(hi)<<4|d)
			hi = -1
		}
	}
	return buf
}

// The frames below were produced by the protobuf classes of aioesphomeapi
// (message bodies) with the framing of api.proto in front of them.
var (
	goldenHelloFrame = mustHex("00 15 01 0a 0f 62 6c 65 32 68 6f 6d 65 64 20 32 2e 30 2e 30 10 01 18 09")
	goldenHelloBody  = goldenHelloFrame[3:]

	goldenRawAdvsFrame = mustHex("00 34 5d 0a 24 08 fe 96 f4 c2 93 98 29 10 85 01 18 01 22 15 02 01 06 03 03 e1 ff 0a ff a4 c1 38 5d 0b 7e 04 12 01 64 0d 10 0a 0c 08 b4 d1 b9 90 a2 03 22 03 02 01 04")
)

func TestReadFrame(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   []byte
		want frame
	}{
		{"hello", goldenHelloFrame, frame{typ: msgHelloRequest, payload: goldenHelloBody}},
		{"ping", []byte{0x00, 0x00, 0x07}, frame{typ: msgPingRequest}},
		{"raw ads", goldenRawAdvsFrame, frame{typ: msgBluetoothLERawAdvertisements, payload: goldenRawAdvsFrame[3:]}},
		{"two byte type", []byte{0x00, 0x00, 0x81, 0x01}, frame{typ: 129}},
	} {
		f, err := readFrame(bufio.NewReader(bytes.NewReader(tc.in)))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if f.typ != tc.want.typ || !bytes.Equal(f.payload, tc.want.payload) {
			t.Errorf("%s: got {%d %x}, want {%d %x}", tc.name, f.typ, f.payload, tc.want.typ, tc.want.payload)
		}
	}
}

// A 128 byte message is the first one with a two byte length varint.
func TestReadFrameTwoByteLength(t *testing.T) {
	payload := bytes.Repeat([]byte{0xAB}, 128)
	stream := appendFrame(nil, msgBluetoothLERawAdvertisements, payload)
	if !bytes.Equal(stream[:4], []byte{0x00, 0x80, 0x01, 0x5D}) {
		t.Fatalf("header = %x, want 00 80 01 5d", stream[:4])
	}
	f, err := readFrame(bufio.NewReader(bytes.NewReader(stream)))
	if err != nil || !bytes.Equal(f.payload, payload) {
		t.Fatalf("payload of %d bytes read back with %v", len(f.payload), err)
	}
}

// Bytes may arrive one at a time; the reader must not lose any.
func TestReadFrameByteByByte(t *testing.T) {
	stream := append(append([]byte{}, goldenHelloFrame...), goldenRawAdvsFrame...)
	stream = append(stream, 0x00, 0x00, 0x08)
	r := bufio.NewReader(iotest.OneByteReader(bytes.NewReader(stream)))
	for i, want := range []int{msgHelloRequest, msgBluetoothLERawAdvertisements, msgPingResponse} {
		f, err := readFrame(r)
		if err != nil || f.typ != want {
			t.Fatalf("frame %d: {%d %v}, want type %d", i, f.typ, err, want)
		}
	}
	if _, err := readFrame(r); !errors.Is(err, io.EOF) {
		t.Errorf("after stream: %v, want io.EOF", err)
	}
}

func TestReadFrameErrors(t *testing.T) {
	cases := map[string]struct {
		in   []byte
		want error
	}{
		"empty":             {nil, io.EOF},
		"encrypted":         {[]byte{0x01, 0x00, 0x04}, ErrEncryptedTransport},
		"bad preamble":      {[]byte{0x02, 0x00, 0x07}, ErrMalformed},
		"truncated":         {[]byte{0x00, 0x10, 0x01, 0x0A}, io.ErrUnexpectedEOF},
		"length not closed": {[]byte{0x00, 0x80}, io.ErrUnexpectedEOF},
		"length too long":   {[]byte{0x00, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01}, ErrMalformed},
		"over size limit":   {[]byte{0x00, 0x81, 0x80, 0x08, 0x07}, ErrMalformed}, // 131073 bytes
		"no message type":   {[]byte{0x00, 0x00}, io.ErrUnexpectedEOF},
		"type not closed":   {[]byte{0x00, 0x01, 0x80}, io.ErrUnexpectedEOF},
		"type overflows":    {[]byte{0x00, 0x0A, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x7F}, ErrMalformed},
	}
	for name, tc := range cases {
		_, err := readFrame(bufio.NewReader(bytes.NewReader(tc.in)))
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
}

// A frame of exactly MaxFrameSize is accepted.
func TestReadFrameAtSizeLimit(t *testing.T) {
	payload := make([]byte, MaxFrameSize)
	stream := appendFrame(nil, msgBluetoothLERawAdvertisements, payload)
	f, err := readFrame(bufio.NewReader(bytes.NewReader(stream)))
	if err != nil || f.typ != msgBluetoothLERawAdvertisements || len(f.payload) != len(payload) {
		t.Fatalf("got {%d, %d bytes, %v}", f.typ, len(f.payload), err)
	}
}

func TestAppendFrame(t *testing.T) {
	if got := appendFrame(nil, msgHelloRequest, goldenHelloBody); !bytes.Equal(got, goldenHelloFrame) {
		t.Errorf("appendFrame = %x, want %x", got, goldenHelloFrame)
	}
	if got := appendFrame(nil, msgPingResponse, nil); !bytes.Equal(got, []byte{0x00, 0x00, 0x08}) {
		t.Errorf("empty message = %x", got)
	}
}
