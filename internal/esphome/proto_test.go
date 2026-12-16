package esphome

import (
	"bytes"
	"errors"
	"math"
	"math/rand"
	"testing"
)

func TestUvarintRoundTrip(t *testing.T) {
	for _, v := range []uint64{0, 1, 0x7F, 0x80, 0xFF, 0x3FFF, 0x4000, 0xA4C1385D0B7E, math.MaxUint32, math.MaxUint64} {
		buf := appendUvarint(nil, v)
		if len(buf) != uvarintLen(v) {
			t.Errorf("uvarintLen(%#x) = %d, encoded %d bytes", v, uvarintLen(v), len(buf))
		}
		got, n, err := uvarint(buf)
		if err != nil || got != v || n != len(buf) {
			t.Errorf("uvarint(%#x): got %#x, %d, %v", v, got, n, err)
		}
	}
}

// Encodings from the protobuf specification.
func TestUvarintKnownEncodings(t *testing.T) {
	cases := map[uint64][]byte{
		1:   {0x01},
		300: {0xAC, 0x02},
		150: {0x96, 0x01},
	}
	for v, want := range cases {
		if got := appendUvarint(nil, v); !bytes.Equal(got, want) {
			t.Errorf("appendUvarint(%d) = %x, want %x", v, got, want)
		}
	}
}

func TestUvarintRejectsMalformed(t *testing.T) {
	cases := map[string][]byte{
		"empty":           {},
		"truncated":       {0x80},
		"eleven bytes":    {0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01},
		"overflows 64bit": {0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x02},
	}
	for name, buf := range cases {
		if _, _, err := uvarint(buf); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: err = %v, want ErrMalformed", name, err)
		}
	}
	// The longest valid encoding: ten bytes, the last one at most 0x01.
	if _, n, err := uvarint([]byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01}); err != nil || n != 10 {
		t.Errorf("ten-byte varint: n = %d, err = %v", n, err)
	}
}

func TestEncoderMatchesProtobufOutput(t *testing.T) {
	// Produced by the protobuf classes of aioesphomeapi:
	// HelloRequest(client_info="ble2homed 2.0.0", api_version_major=1, api_version_minor=9)
	want := []byte{
		0x0A, 0x0F, 'b', 'l', 'e', '2', 'h', 'o', 'm', 'e', 'd', ' ', '2', '.', '0', '.', '0',
		0x10, 0x01,
		0x18, 0x09,
	}
	if got := helloRequest("ble2homed 2.0.0"); !bytes.Equal(got, want) {
		t.Errorf("helloRequest = %x, want %x", got, want)
	}
}

func TestEncoderSkipsZeroValues(t *testing.T) {
	var e encoder
	e.uint32(1, 0)
	e.str(2, "")
	e.bytes(3, nil)
	e.sint32(4, 0)
	if len(e.buf) != 0 {
		t.Errorf("zero values encoded: %x", e.buf)
	}
}

func TestEncoderSint32Zigzag(t *testing.T) {
	// -67 is encoded as 133 = 0x85 0x01 (see the raw advertisement golden test).
	var e encoder
	e.sint32(2, -67)
	if want := []byte{0x10, 0x85, 0x01}; !bytes.Equal(e.buf, want) {
		t.Errorf("sint32(-67) = %x, want %x", e.buf, want)
	}
	for _, v := range []int32{0, 1, -1, 127, -128, math.MaxInt32, math.MinInt32} {
		var e encoder
		e.sint32(1, v)
		if v == 0 { // zero is not encoded at all
			if len(e.buf) != 0 {
				t.Errorf("sint32(0) encoded: %x", e.buf)
			}
			continue
		}
		d := &decoder{buf: e.buf}
		if !d.next() || d.field != 1 || d.sint32() != v || d.Err() != nil {
			t.Errorf("sint32 round trip of %d failed: field %d, err %v", v, d.field, d.Err())
		}
	}
}

func TestDecoderSkipsUnknownFields(t *testing.T) {
	// field 1 varint, unknown fields of every wire type, then field 2 as a
	// string (the test reads it as varint) and field 4 as a string.
	buf := []byte{
		0x08, 0x2A, // 1: 42
		0x19, 1, 2, 3, 4, 5, 6, 7, 8, // 3: fixed64 (unknown here)
		0x1A, 0x03, 'a', 'b', 'c', // 3: bytes
		0x35, 1, 2, 3, 4, // 6: fixed32
		0x12, 0x02, 'h', 'i', // 2: string (wrong wire type for field 2)
		0x22, 0x02, 'o', 'k', // 4: string
	}
	d := &decoder{buf: buf}
	var got [5]uint64
	for d.next() {
		switch d.field {
		case 1:
			got[1] = d.uint()
		case 2:
			got[2] = d.uint() // wire type mismatch: skipped, stays 0
		case 4:
			got[4] = uint64(len(d.bytes()))
		default:
			d.skip()
		}
	}
	if d.Err() != nil {
		t.Fatalf("Err = %v", d.Err())
	}
	if got != [5]uint64{0, 42, 0, 0, 2} {
		t.Errorf("fields = %v", got)
	}
}

func TestDecoderRejectsMalformed(t *testing.T) {
	cases := map[string][]byte{
		"field number 0":     {0x00},
		"varint not closed":  {0x08, 0x80},
		"group start":        {0x0B},
		"group end":          {0x0C},
		"wire type 7":        {0x0F},
		"length beyond end":  {0x12, 0x05, 'a'},
		"length overflow":    {0x12, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x7F},
		"fixed64 truncated":  {0x19, 1, 2, 3},
		"fixed32 truncated":  {0x1D, 1, 2, 3, 4, 5, 6, 7},
		"type varint broken": {0x80},
	}
	for name, buf := range cases {
		d := &decoder{buf: buf}
		for d.next() {
			d.skip()
		}
		if !errors.Is(d.Err(), ErrMalformed) {
			t.Errorf("%s: Err = %v, want ErrMalformed", name, d.Err())
		}
	}
}

// Random input must never panic and never read outside the buffer.
func TestDecoderGarbageDoesNotPanic(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 20000; i++ {
		buf := make([]byte, rng.Intn(40))
		rng.Read(buf)
		for _, dec := range []*decoder{
			{buf: buf},
			{buf: appendFrame(nil, 93, buf)[3:]},
		} {
			for dec.next() {
				switch dec.field & 3 {
				case 0:
					dec.uint()
				case 1:
					dec.bytes()
				case 2:
					dec.sint32()
				default:
					dec.skip()
				}
			}
		}
		if _, err := decodeRawAdvertisements(buf); err != nil && !errors.Is(err, ErrMalformed) {
			t.Fatalf("unexpected error %v for %x", err, buf)
		}
	}
}
