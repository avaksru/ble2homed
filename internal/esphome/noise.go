package esphome

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"

	"github.com/flynn/noise"
)

// ESPHome encrypts the native API with Noise_NNpsk0_25519_ChaChaPoly_SHA256,
// where the pre-shared key is the base64 "encryption key" of the device
// (esphome/components/api/api_frame_helper_noise.cpp, aioesphomeapi
// _frame_helper/noise.py). Every frame of the encrypted transport is
//
//	0x01 | uint16 big-endian length | payload
//
// The handshake exchanges unencrypted frames whose payload starts with a
// status byte; after it every payload is one Noise message: the plaintext
// followed by its 16-byte authentication tag. A message inside is
//
//	uint16 big-endian message type | uint16 big-endian length | protobuf message
//
// A connection is set up like this:
//
//	client                             device
//	------                             ------
//	01 00 00                           (client hello, an empty frame)
//	01 LL LL 00 | e                    (first handshake message, sent together with the hello)
//	                                  01 LL LL 01 | name | 00 | mac | 00  (server hello)
//	                                  01 LL LL 00 | e, ee
const (
	noiseIndicator     = 0x01
	noiseHeaderSize    = 3  // indicator and payload length
	noiseTagSize       = 16 // ChaCha20-Poly1305 tag at the end of every encrypted payload
	noiseMsgHeaderSize = 4  // message type and length inside the encryption

	// The device limits handshake frames to 128 bytes.
	maxNoiseHandshakeFrame = 128

	// The 16-bit length limits a frame payload, and a message sits inside
	// it with its header and tag.
	maxNoiseFrame   = 0xFFFF
	maxNoisePayload = maxNoiseFrame - noiseMsgHeaderSize - noiseTagSize

	// noiseHandshakeReplyLen is the size of the device's handshake message
	// (<- e, ee): its ephemeral public key and the tag.
	noiseHandshakeReplyLen = 32 + noiseTagSize

	handshakeOK     = 0x00
	handshakeReject = 0x01

	// rejectMACFailure is the reason text devices send when the key does not match.
	rejectMACFailure = "Handshake MAC failure"
)

// noisePrologue is hashed into the handshake: "NoiseAPIInit" followed by the
// big-endian length of the client hello, which is empty.
var noisePrologue = []byte("NoiseAPIInit\x00\x00")

// noiseHello is the client hello: an empty frame.
var noiseHello = []byte{noiseIndicator, 0x00, 0x00}

// noiseCipherSuite is created once: the Noise states keep a reference to it
// and refuse to work with a copy.
var noiseCipherSuite = noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256)

var (
	// ErrInvalidEncryptionKey is returned when the device rejects the
	// handshake, or when a frame of an established connection fails to
	// authenticate: the configured key does not match the key of the device.
	ErrInvalidEncryptionKey = errors.New("esphome: invalid encryption key")

	// ErrEncryptionNotSupported is returned when a key is configured but the
	// device does not use encryption: it drops the encrypted hello.
	ErrEncryptionNotSupported = errors.New("esphome: proxy has no encryption enabled, but a key is configured")

	// ErrHandshakeFailed is returned for an encrypted handshake that fails
	// for another reason.
	ErrHandshakeFailed = errors.New("esphome: encrypted handshake failed")
)

// noiseTransport is the encrypted transport of an established connection.
// Messages are encrypted and decrypted in order, each with the next nonce.
type noiseTransport struct {
	send *noise.CipherState
	recv *noise.CipherState
}

// newNoiseHandshakeState creates the initiator's state of the handshake. key
// is the 32-byte pre-shared key; ephemeral is the private half of the
// ephemeral key pair (a fresh random value, except in tests).
func newNoiseHandshakeState(key, ephemeral []byte) (*noise.HandshakeState, error) {
	return noise.NewHandshakeState(noise.Config{
		CipherSuite:           noiseCipherSuite,
		Random:                bytes.NewReader(ephemeral),
		Pattern:               noise.HandshakeNN,
		PresharedKeyPlacement: 0,
		PresharedKey:          key,
		Initiator:             true,
		Prologue:              noisePrologue,
	})
}

// startNoise performs the handshake on a connection. r is the connection's
// buffered reader and write sends one block of bytes. It returns the
// transport for the messages that follow the handshake and the name and MAC
// from the device's hello.
func startNoise(r *bufio.Reader, write func([]byte) error, key []byte) (*noiseTransport, serverHello, error) {
	ephemeral := make([]byte, 32)
	if _, err := rand.Read(ephemeral); err != nil {
		return nil, serverHello{}, fmt.Errorf("generating handshake key: %w", err)
	}
	return startNoiseWith(r, write, key, ephemeral)
}

// startNoiseWith is startNoise with the private half of the client's
// ephemeral key given; tests use it to replay recorded sessions.
func startNoiseWith(r *bufio.Reader, write func([]byte) error, key, ephemeral []byte) (*noiseTransport, serverHello, error) {
	var hello serverHello

	hs, err := newNoiseHandshakeState(key, ephemeral)
	if err != nil {
		return nil, hello, fmt.Errorf("starting handshake: %w", err)
	}

	// The hello and the first handshake message go out together.
	first, _, _, err := hs.WriteMessage(nil, nil)
	if err != nil {
		return nil, hello, fmt.Errorf("starting handshake: %w", err)
	}
	buf := make([]byte, 0, len(noiseHello)+noiseHeaderSize+1+len(first))
	buf = append(buf, noiseHello...)
	buf = appendNoiseHeader(buf, 1+len(first))
	buf = append(buf, handshakeOK)
	buf = append(buf, first...)
	if err := write(buf); err != nil {
		if connectionClosed(err) {
			// A device without a key answers an encrypted hello by closing
			// the connection; one with a key sends its hello first.
			return nil, hello, fmt.Errorf("%w: the device closed the connection during the encrypted hello", ErrEncryptionNotSupported)
		}
		return nil, hello, fmt.Errorf("sending hello: %w", err)
	}

	// Server hello: the chosen protocol, then the device name and MAC, each
	// ended by a zero byte (older devices send neither).
	frame, err := readNoiseFrame(r, maxNoiseHandshakeFrame)
	if err != nil {
		if connectionClosed(err) {
			// A device without a key answers an encrypted hello by closing
			// the connection; one with a key sends its hello first.
			return nil, hello, fmt.Errorf("%w: the device dropped the encrypted hello without answering", ErrEncryptionNotSupported)
		}
		return nil, hello, readFailed("waiting for the device hello", err)
	}
	if len(frame) == 0 {
		return nil, hello, fmt.Errorf("%w: device hello is empty", ErrHandshakeFailed)
	}
	if frame[0] != 0x01 {
		return nil, hello, fmt.Errorf("%w: device selected protocol 0x%02X", ErrHandshakeFailed, frame[0])
	}
	hello = parseServerHello(frame[1:])

	// Handshake reply: the status byte and the device's message, or a reject.
	frame, err = readNoiseFrame(r, maxNoiseHandshakeFrame)
	if err != nil {
		return nil, hello, readFailed("waiting for the handshake reply", err)
	}
	if len(frame) == 0 {
		return nil, hello, fmt.Errorf("%w: handshake reply is empty", ErrHandshakeFailed)
	}
	switch frame[0] {
	case handshakeReject:
		reason := printable(frame[1:])
		if reason == rejectMACFailure {
			return nil, hello, fmt.Errorf("%w: the device rejected the handshake", ErrInvalidEncryptionKey)
		}
		return nil, hello, fmt.Errorf("%w: device rejected the handshake (%s)", ErrHandshakeFailed, reason)
	case handshakeOK:
	default:
		return nil, hello, fmt.Errorf("%w: handshake status 0x%02X", ErrHandshakeFailed, frame[0])
	}
	if len(frame) != 1+noiseHandshakeReplyLen {
		return nil, hello, fmt.Errorf("%w: handshake message of %d bytes, want %d", ErrHandshakeFailed, len(frame)-1, noiseHandshakeReplyLen)
	}
	// The cipher states come back as "initiator to responder, responder to
	// initiator", whoever completes the handshake; this side is the initiator.
	_, send, recv, err := hs.ReadMessage(nil, frame[1:])
	if err != nil {
		return nil, hello, fmt.Errorf("%w: the handshake message of the device failed to authenticate", ErrInvalidEncryptionKey)
	}
	return &noiseTransport{send: send, recv: recv}, hello, nil
}

// serverHello holds the fields of the device's hello frame.
type serverHello struct {
	name string // device name (its hostname in ESPHome)
	mac  string // MAC address of the device
}

func parseServerHello(p []byte) serverHello {
	var h serverHello
	if i := bytes.IndexByte(p, 0); i >= 0 {
		h.name = printable(p[:i])
		if j := bytes.IndexByte(p[i+1:], 0); j >= 0 {
			h.mac = printable(p[i+1 : i+1+j])
		}
	}
	return h
}

// read decodes one message of the encrypted transport. The payload aliases
// the frame buffer and stays valid until the next read.
func (t *noiseTransport) read(r *bufio.Reader) (frame, error) {
	buf, err := readNoiseFrame(r, maxNoiseFrame)
	if err != nil {
		return frame{}, err
	}
	msg, err := t.recv.Decrypt(buf[:0], nil, buf)
	if err != nil {
		return frame{}, fmt.Errorf("%w: a message of the device failed to authenticate", ErrInvalidEncryptionKey)
	}
	if len(msg) < noiseMsgHeaderSize {
		return frame{}, fmt.Errorf("%w: encrypted message of %d bytes", ErrMalformed, len(msg))
	}
	size := int(binary.BigEndian.Uint16(msg[2:4]))
	if size > len(msg)-noiseMsgHeaderSize {
		return frame{}, fmt.Errorf("%w: encrypted message declares %d bytes, has %d", ErrMalformed, size, len(msg)-noiseMsgHeaderSize)
	}
	return frame{
		typ:     int(binary.BigEndian.Uint16(msg[0:2])),
		payload: msg[noiseMsgHeaderSize : noiseMsgHeaderSize+size],
	}, nil
}

// encode encrypts one message into a complete frame.
func (t *noiseTransport) encode(typ int, payload []byte) ([]byte, error) {
	if len(payload) > maxNoisePayload {
		return nil, fmt.Errorf("%w: message of %d bytes exceeds the limit of %d", ErrMalformed, len(payload), maxNoisePayload)
	}
	if typ < 0 || typ > 0xFFFF {
		return nil, fmt.Errorf("%w: message type %d does not fit the encrypted transport", ErrMalformed, typ)
	}

	// The header is encrypted in place together with the message; the tag
	// is appended after it.
	buf := make([]byte, noiseHeaderSize, noiseHeaderSize+noiseMsgHeaderSize+len(payload)+noiseTagSize)
	buf[0] = noiseIndicator
	buf = append(buf, byte(typ>>8), byte(typ), byte(len(payload)>>8), byte(len(payload)))
	buf = append(buf, payload...)
	sealed, err := t.send.Encrypt(buf[:noiseHeaderSize], nil, buf[noiseHeaderSize:])
	if err != nil {
		return nil, fmt.Errorf("esphome: encrypting message: %w", err)
	}
	binary.BigEndian.PutUint16(sealed[1:3], uint16(len(sealed)-noiseHeaderSize))
	return sealed, nil
}

// readNoiseFrame reads one frame of the encrypted transport and returns its
// payload, which must not be longer than limit. A frame with the plaintext
// indicator means that the device does not use encryption.
func readNoiseFrame(r *bufio.Reader, limit int) ([]byte, error) {
	indicator, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	switch indicator {
	case noiseIndicator:
	case preamblePlain:
		return nil, fmt.Errorf("%w: the device answered in plaintext", ErrEncryptionNotSupported)
	default:
		return nil, fmt.Errorf("%w: frame indicator 0x%02X", ErrMalformed, indicator)
	}
	return readNoisePayload(r, limit)
}

// readNoisePayload reads the length and the payload of a frame whose
// indicator was read already; the payload must not be longer than limit.
func readNoisePayload(r *bufio.Reader, limit int) ([]byte, error) {
	var length [2]byte
	if _, err := io.ReadFull(r, length[:]); err != nil {
		return nil, err
	}
	size := int(binary.BigEndian.Uint16(length[:]))
	if size > limit {
		return nil, fmt.Errorf("%w: frame of %d bytes exceeds limit %d", ErrMalformed, size, limit)
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// appendNoiseHeader appends the frame header of a payload of size bytes.
func appendNoiseHeader(dst []byte, size int) []byte {
	return append(dst, noiseIndicator, byte(size>>8), byte(size))
}

// readFailed explains a read that ended the handshake after the client's
// hello was sent. A device that closes the connection once it answered the
// hello has another key. A timeout is reported as the connection error it
// is, so that it is retried as one.
func readFailed(stage string, err error) error {
	if errors.Is(err, ErrEncryptionNotSupported) {
		return err
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("%s: %w", stage, err)
	}
	if connectionClosed(err) {
		return fmt.Errorf("%w: the device closed the connection %s; check that the key matches the device", ErrInvalidEncryptionKey, stage)
	}
	return fmt.Errorf("%w: %s: %w", ErrHandshakeFailed, stage, err)
}

// connectionClosed reports whether err is the peer closing the connection.
func connectionClosed(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}

// printable turns bytes from a device into text that is safe to log:
// printable ASCII only, at most 64 characters.
func printable(b []byte) string {
	const max = 64
	var out []byte
	for _, c := range b {
		if len(out) == max {
			break
		}
		if c < 0x20 || c > 0x7E {
			c = '.'
		}
		out = append(out, c)
	}
	return string(out)
}
