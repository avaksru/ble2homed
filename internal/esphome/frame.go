package esphome

import (
	"bufio"
	"errors"
	"fmt"
	"io"
)

// Frame layout of the plaintext native API (api.proto, BASE PACKETS):
//
//	0x00 | varint length | varint message type | protobuf message
//
// The length covers only the protobuf message, not the message type. Encrypted
// connections (Noise) start their frames with a different preamble.
const (
	preamblePlain = 0x00
	preambleNoise = 0x01
)

// MaxFrameSize is the largest payload accepted from a device. ESPHome
// devices limit their own outgoing messages to 32 KiB (8 KiB on ESP8266);
// the client-side limit only has to sit above that to reject garbage.
const MaxFrameSize = 64 * 1024

// ErrEncryptedTransport is returned when the device requires the encrypted
// transport and the source has no key.
var ErrEncryptedTransport = errors.New("esphome: device requires encryption, but no key is configured")

// frame is one decoded frame; payload aliases the buffer it was read into.
type frame struct {
	typ     int
	payload []byte
}

// readUvarint reads one varint from r. It returns io.EOF only when nothing
// was read, a partial varint is io.ErrUnexpectedEOF.
func readUvarint(r *bufio.Reader) (uint64, error) {
	var buf [maxVarintLen]byte
	for i := range buf {
		b, err := r.ReadByte()
		if err != nil {
			if err == io.EOF && i > 0 {
				err = io.ErrUnexpectedEOF
			}
			return 0, err
		}
		buf[i] = b
		if b < 0x80 {
			v, _, err := uvarint(buf[:i+1])
			return v, err
		}
	}
	return 0, fmt.Errorf("%w: varint longer than %d bytes", ErrMalformed, maxVarintLen)
}

// readFrame reads one frame. A clean close by the peer is reported as io.EOF.
func readFrame(r *bufio.Reader) (frame, error) {
	preamble, err := r.ReadByte()
	if err != nil {
		return frame{}, err
	}
	switch preamble {
	case preamblePlain:
	case preambleNoise:
		return frame{}, ErrEncryptedTransport
	default:
		return frame{}, fmt.Errorf("%w: preamble 0x%02x", ErrMalformed, preamble)
	}

	size, err := readUvarint(r)
	if err != nil {
		return frame{}, fmt.Errorf("%w: frame length: %w", ErrMalformed, err)
	}
	if size > MaxFrameSize {
		return frame{}, fmt.Errorf("%w: frame of %d bytes exceeds limit %d", ErrMalformed, size, MaxFrameSize)
	}
	typ, err := readUvarint(r)
	if err == io.EOF {
		return frame{}, io.ErrUnexpectedEOF
	}
	if err != nil {
		return frame{}, fmt.Errorf("%w: message type: %w", ErrMalformed, err)
	}
	if typ > maxMessageType {
		return frame{}, fmt.Errorf("%w: message type %d", ErrMalformed, typ)
	}
	buf := make([]byte, size)
	if _, err := io.ReadFull(r, buf); err != nil {
		return frame{}, err
	}
	return frame{typ: int(typ), payload: buf}, nil
}

// maxMessageType bounds the message type so it fits an int on 32-bit builds.
const maxMessageType = 1<<31 - 1

// appendFrame appends the frame for one message to dst.
func appendFrame(dst []byte, typ int, payload []byte) []byte {
	dst = append(dst, preamblePlain)
	dst = appendUvarint(dst, uint64(len(payload)))
	dst = appendUvarint(dst, uint64(typ))
	return append(dst, payload...)
}
