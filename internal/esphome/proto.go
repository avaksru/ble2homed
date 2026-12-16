package esphome

import "errors"

// ErrMalformed is returned for data that does not follow the protobuf wire
// format or the frame layout of the native API.
var ErrMalformed = errors.New("esphome: malformed message")

// Protobuf wire types used by the native API messages.
const (
	wireVarint   = 0
	wireFixed64  = 1
	wireBytes    = 2
	wireStartTag = 3 // deprecated groups, never produced by the API
	wireEndTag   = 4
	wireFixed32  = 5
)

// maxVarintLen is the length of the longest encoding of a 64-bit varint.
const maxVarintLen = 10

// appendUvarint appends v in protobuf varint encoding to dst.
func appendUvarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

// uvarintLen returns the number of bytes appendUvarint uses for v.
func uvarintLen(v uint64) int {
	n := 1
	for v >= 0x80 {
		v >>= 7
		n++
	}
	return n
}

// uvarint decodes one varint from the start of buf. It returns ErrMalformed
// for a truncated or longer-than-64-bit encoding.
func uvarint(buf []byte) (v uint64, n int, err error) {
	for i, b := range buf {
		if i == maxVarintLen || (i == maxVarintLen-1 && b > 1) {
			return 0, 0, ErrMalformed
		}
		v |= uint64(b&0x7f) << (7 * uint(i))
		if b < 0x80 {
			return v, i + 1, nil
		}
	}
	return 0, 0, ErrMalformed
}

// encoder builds one protobuf message. As in proto3, zero values are not
// written: a missing field decodes to zero on the other side.
type encoder struct{ buf []byte }

func (e *encoder) tag(field, wire int) {
	e.buf = appendUvarint(e.buf, uint64(field)<<3|uint64(wire))
}

func (e *encoder) uint(field int, v uint64) {
	if v == 0 {
		return
	}
	e.tag(field, wireVarint)
	e.buf = appendUvarint(e.buf, v)
}

func (e *encoder) uint32(field int, v uint32) { e.uint(field, uint64(v)) }

// sint32 writes v as a zig-zag encoded sint32 (the rssi field type in api.proto).
func (e *encoder) sint32(field int, v int32) {
	e.uint(field, uint64(uint32(v)<<1^uint32(v>>31)))
}

// bytes writes a length-delimited field; empty values are skipped.
func (e *encoder) bytes(field int, b []byte) {
	if len(b) == 0 {
		return
	}
	e.tag(field, wireBytes)
	e.buf = appendUvarint(e.buf, uint64(len(b)))
	e.buf = append(e.buf, b...)
}

func (e *encoder) str(field int, s string) { e.bytes(field, []byte(s)) }

// decoder walks the fields of one encoded protobuf message. Reading functions
// consume the current field; a field with an unexpected wire type is treated
// as unknown and skipped. A failure is sticky and stops next() from
// returning true; read it with Err() when the walk is over.
type decoder struct {
	buf   []byte
	pos   int
	field int
	wire  int
	err   error
}

func (d *decoder) fail(err error) {
	if d.err == nil {
		d.err = err
	}
}

// next advances to the next field. It returns false at the end of the
// message or when the input is malformed.
func (d *decoder) next() bool {
	if d.err != nil || d.pos == len(d.buf) {
		return false
	}
	key, n, err := uvarint(d.buf[d.pos:])
	if err != nil {
		d.fail(err)
		return false
	}
	d.pos += n
	d.field, d.wire = int(key>>3), int(key&7)
	if d.field == 0 {
		d.fail(ErrMalformed)
		return false
	}
	return true
}

// Err reports the first decoding failure, if any.
func (d *decoder) Err() error { return d.err }

// skip drops the current field.
func (d *decoder) skip() {
	n := 0
	switch d.wire {
	case wireVarint:
		_, m, err := uvarint(d.buf[d.pos:])
		if err != nil {
			d.fail(err)
			return
		}
		n = m
	case wireFixed64:
		n = 8
	case wireFixed32:
		n = 4
	case wireBytes:
		length, m, err := uvarint(d.buf[d.pos:])
		if err != nil {
			d.fail(err)
			return
		}
		if length > uint64(len(d.buf)-d.pos-m) {
			d.fail(ErrMalformed)
			return
		}
		n = m + int(length)
	default:
		d.fail(ErrMalformed)
		return
	}
	if n > len(d.buf)-d.pos {
		d.fail(ErrMalformed)
		return
	}
	d.pos += n
}

// uint reads a varint field; it returns 0 for any other wire type.
func (d *decoder) uint() uint64 {
	if d.wire != wireVarint {
		d.skip()
		return 0
	}
	v, n, err := uvarint(d.buf[d.pos:])
	if err != nil {
		d.fail(err)
		return 0
	}
	d.pos += n
	return v
}

// bytes reads a length-delimited field. The result aliases the message
// buffer; it returns nil for any other wire type.
func (d *decoder) bytes() []byte {
	if d.wire != wireBytes {
		d.skip()
		return nil
	}
	length, m, err := uvarint(d.buf[d.pos:])
	if err != nil {
		d.fail(err)
		return nil
	}
	start := d.pos + m
	if length > uint64(len(d.buf)-start) {
		d.fail(ErrMalformed)
		return nil
	}
	if length == 0 {
		return nil
	}
	d.pos = start + int(length)
	return d.buf[start : start+int(length)]
}

// sint32 reads a zig-zag encoded varint as int32.
func (d *decoder) sint32() int32 {
	v := d.uint()
	return int32(uint32(v>>1) ^ -uint32(v&1))
}
