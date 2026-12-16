package esphome

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/flynn/noise"
)

// goldenNoisePSK and the frames below were produced by the reference Noise
// library noiseprotocol 0.3.1 (the one behind aioesphomeapi): a complete
// session of an initiator and a responder with fixed keys, framed the way
// ESPHome does it. The tests replay the client's side with the same keys.
//
//	key:          bytes 0x01..0x20 (base64 AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA=)
//	client's e:   bytes 0x10..0x2f
//	device's e:   bytes 0x40..0x5f
//	server hello: protocol 0x01, name "test-node", MAC AA:BB:CC:DD:EE:FF
//	messages:     HelloRequest, PingRequest (client); HelloResponse,
//	              BluetoothLERawAdvertisementsResponse, PingRequest (device)
var (
	goldenNoisePSK = []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18, 0x19, 0x1a, 0x1b, 0x1c, 0x1d, 0x1e, 0x1f, 0x20}

	goldenNoiseEphemeral = mustHex("10 11 12 13 14 15 16 17 18 19 1a 1b 1c 1d 1e 1f 20 21 22 23 24 25 26 27 28 29 2a 2b 2c 2d 2e 2f")

	// What the client sends first: the empty hello and the first handshake message.
	goldenNoiseClientFirst = mustHex("01 00 00 01 00 31 00 d8 9e 3b ad 79 43 7d be d9 f8 43 41 83 04 f4 60 ff 05 c7 fe 81 fe 4a 95 77 a8 04 cb 93 67 ff 66 50 cf 2b b0 02 63 dd b9 87 89 86 d9 c1 7c 84 a1")
	// What the device sends before any key is used.
	goldenNoiseServerHello = mustHex("01 00 1d 01 74 65 73 74 2d 6e 6f 64 65 00 41 41 3a 42 42 3a 43 43 3a 44 44 3a 45 45 3a 46 46 00")
	// <- e, ee: the device's handshake message behind its status byte.
	goldenNoiseHandshakeReply = mustHex("01 00 31 00 79 a6 31 ee de 1b f9 c9 8f 12 03 2c de ad d0 e7 a0 79 39 8f c7 86 b8 8c c8 46 ec 89 af 85 a5 1a df 69 49 16 26 0a 0d e8 f3 4b 59 4c 65 fd ed 88")

	goldenNoiseClientHello     = mustHex("01 00 29 bf e8 41 9b c4 37 32 d7 34 0d a5 1e 7f 82 e0 70 e6 c3 f8 97 64 f4 e2 9d 97 28 0b b3 22 98 33 e1 3b a5 90 6b 61 f3 43 47 4f")
	goldenNoiseClientPing      = mustHex("01 00 14 20 8e f2 46 a0 bf b9 37 35 56 11 ae 55 16 8a 44 57 c3 79 21")
	goldenNoiseServerHelloResp = mustHex("01 00 1f 3c 32 b2 1a c2 b1 54 fb 14 54 05 3b de 86 9b 4d fb f8 be ee 1c e8 97 24 f7 12 d7 45 ce bb 02")
	goldenNoiseServerRawAdvs   = mustHex("01 00 48 fe 1e af 4f f4 4e 5f d0 f7 9a 42 ef e5 61 8e e5 3d 75 c7 ad 7b 9b 6a 36 73 53 fb d2 5e 3f 0e 9d 68 94 43 2e e7 7e d2 22 d1 48 ee af d9 94 68 3d 6c 10 95 42 2b 7b 63 47 47 0e 15 bf 14 d4 4b f9 0b 07 b7 26 c3 f5 ed b1")
	goldenNoiseServerPing      = mustHex("01 00 14 7c e5 9f 3a ed 43 12 8e 12 37 91 fa 05 95 0c 75 f8 ba 0e 9c")
)

// goldenNoiseHandshake replays the recorded handshake from the client's side
// and checks what the client sent.
func goldenNoiseHandshake(t *testing.T, r *bufio.Reader) (*noiseTransport, serverHello) {
	t.Helper()
	var sent bytes.Buffer
	tr, hello, err := startNoiseWith(r, func(b []byte) error { _, err := sent.Write(b); return err },
		goldenNoisePSK, goldenNoiseEphemeral)
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	if !bytes.Equal(sent.Bytes(), goldenNoiseClientFirst) {
		t.Errorf("client's first block = % x, want % x", sent.Bytes(), goldenNoiseClientFirst)
	}
	if hello != (serverHello{name: "test-node", mac: "AA:BB:CC:DD:EE:FF"}) {
		t.Errorf("server hello = %+v", hello)
	}
	return tr, hello
}

// hex formats bytes the way mustHex reads them.
func hex(b []byte) string {
	const digits = "0123456789abcdef"
	var s strings.Builder
	for i, c := range b {
		if i > 0 {
			s.WriteByte(' ')
		}
		s.WriteByte(digits[c>>4])
		s.WriteByte(digits[c&0x0F])
	}
	return s.String()
}

func handshakeStream(t *testing.T, parts ...[]byte) *bufio.Reader {
	t.Helper()
	return bufio.NewReader(bytes.NewReader(bytes.Join(parts, nil)))
}

// The handshake and the messages of a recorded session match the reference
// implementation byte for byte, in both directions.
func TestNoiseGoldenSession(t *testing.T) {
	tr, _ := goldenNoiseHandshake(t, handshakeStream(t, goldenNoiseServerHello, goldenNoiseHandshakeReply))

	device := handshakeStream(t, goldenNoiseServerHelloResp, goldenNoiseServerRawAdvs, goldenNoiseServerPing)
	for i, want := range []frame{
		{msgHelloResponse, mustHex("10 01 1a 07 32 30 32 36 2e 31 32")},
		{msgBluetoothLERawAdvertisements, goldenRawAdvsFrame[3:]},
		{msgPingRequest, nil},
	} {
		f, err := tr.read(device)
		if err != nil {
			t.Fatalf("device message %d: %v", i, err)
		}
		if f.typ != want.typ || !bytes.Equal(f.payload, want.payload) {
			t.Errorf("device message %d = {%d, %x}, want {%d, %x}", i, f.typ, f.payload, want.typ, want.payload)
		}
	}
	if _, err := tr.read(device); !errors.Is(err, io.EOF) {
		t.Errorf("after the last message: %v, want io.EOF", err)
	}

	for _, tc := range []struct {
		typ     int
		payload []byte
		want    []byte
	}{
		{msgHelloRequest, goldenHelloBody, goldenNoiseClientHello},
		{msgPingRequest, nil, goldenNoiseClientPing},
	} {
		if got, err := tr.encode(tc.typ, tc.payload); err != nil || !bytes.Equal(got, tc.want) {
			t.Errorf("encode(%d, %x) = % x, %v; want % x", tc.typ, tc.payload, got, err, tc.want)
		}
	}
}

// The frames may arrive in arbitrary pieces: one byte per read, or cut at
// every second byte.
func TestNoiseGoldenStreamPieces(t *testing.T) {
	stream := bytes.Join([][]byte{goldenNoiseServerHello, goldenNoiseHandshakeReply, goldenNoiseServerHelloResp, goldenNoiseServerRawAdvs}, nil)
	for name, r := range map[string]*bufio.Reader{
		"one byte at a time":  bufio.NewReader(iotest.OneByteReader(bytes.NewReader(stream))),
		"two bytes at a time": bufio.NewReader(shortReader{bytes.NewReader(stream), 2}),
	} {
		tr, _ := goldenNoiseHandshake(t, r)
		for i, want := range []int{msgHelloResponse, msgBluetoothLERawAdvertisements} {
			f, err := tr.read(r)
			if err != nil || f.typ != want {
				t.Errorf("%s: message %d = {%d, %v}, want type %d", name, i, f.typ, err, want)
			}
		}
	}
}

// noiseWire is a frame of the encrypted transport around the payload.
func noiseWire(payload ...byte) []byte {
	return append([]byte{noiseIndicator, byte(len(payload) >> 8), byte(len(payload))}, payload...)
}

// wireHex is noiseWire as mustHex text.
func wireHex(payload ...byte) string { return hex(noiseWire(payload...)) }

// reject is a frame in which the device refuses the handshake.
func reject(reason string) string { return wireHex(append([]byte{handshakeReject}, reason...)...) }

// A handshake that does not complete ends in an error that names the cause.
func TestNoiseHandshakeErrors(t *testing.T) {
	hello := hex(goldenNoiseServerHello) // the device hello of the recorded session
	reply := goldenNoiseHandshakeReply[noiseHeaderSize+1:]
	tampered := bytes.Clone(reply)
	tampered[0] ^= 0x80

	cases := map[string]struct {
		device string // what the device sends, if anything
		want   error
		text   string // in the error text
	}{
		// No hello: a device without a key drops the encrypted hello.
		"closed before the hello": {"", ErrEncryptionNotSupported, "dropped the encrypted hello without answering"},
		"closed inside the hello": {hello[:len(hello)-5], ErrEncryptionNotSupported, ""},
		"answers in plaintext":    {"00 12 01 0a 10", ErrEncryptionNotSupported, "answered in plaintext"},

		// A hello that cannot be understood.
		"bad frame indicator":  {"02 00 01 00", ErrMalformed, "indicator 0x02"},
		"hello frame too long": {"01 00 81", ErrMalformed, "exceeds limit 128"},
		"empty hello":          {wireHex(), ErrHandshakeFailed, "hello is empty"},
		"unknown protocol":     {wireHex(0x02, 0x00), ErrHandshakeFailed, "protocol 0x02"},

		// A hello, then no handshake reply.
		"closed after the hello":   {hello, ErrInvalidEncryptionKey, "closed the connection waiting for the handshake reply"},
		"reply frame cut off":      {hello + " 01 00 31 00", ErrInvalidEncryptionKey, "closed the connection"},
		"empty reply frame":        {hello + " " + wireHex(), ErrHandshakeFailed, "reply is empty"},
		"unknown status":           {hello + " " + wireHex(0x02), ErrHandshakeFailed, "status 0x02"},
		"reject: MAC failure":      {hello + " " + reject("Handshake MAC failure"), ErrInvalidEncryptionKey, "rejected the handshake"},
		"reject: packet length":    {hello + " " + reject("Bad handshake packet len"), ErrHandshakeFailed, "(Bad handshake packet len)"},
		"reject: unusable text":    {hello + " " + reject("A\x00\xff\x7f"), ErrHandshakeFailed, "(A...)"},
		"message too short":        {hello + " " + wireHex(append([]byte{handshakeOK}, reply[:47]...)...), ErrHandshakeFailed, "47 bytes"},
		"message too long":         {hello + " " + wireHex(append([]byte{handshakeOK}, append(bytes.Clone(reply), 0)...)...), ErrHandshakeFailed, "49 bytes"},
		"message is not authentic": {hello + " " + wireHex(append([]byte{handshakeOK}, tampered...)...), ErrInvalidEncryptionKey, "failed to authenticate"},

		// Old devices send neither a name nor a MAC.
		"hello without name and MAC": {wireHex(0x01) + " " + hex(goldenNoiseHandshakeReply) + " " + hex(goldenNoiseServerHelloResp), nil, ""},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := bufio.NewReader(bytes.NewReader(mustHex(tc.device)))
			tr, hello, err := startNoiseWith(r, func([]byte) error { return nil }, goldenNoisePSK, goldenNoiseEphemeral)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.text != "" && !strings.Contains(err.Error(), tc.text) {
				t.Errorf("err = %q, want it to contain %q", err, tc.text)
			}
			if tc.want == nil {
				if hello.name != "" || hello.mac != "" {
					t.Errorf("server hello = %+q", hello)
				}
				if f, err := tr.read(r); err != nil || f.typ != msgHelloResponse {
					t.Errorf("after the handshake: read = {%d, %v}", f.typ, err)
				}
			}
		})
	}
}

// Another key than the one of the recorded session fails the handshake.
func TestNoiseHandshakeWrongKey(t *testing.T) {
	key := bytes.Clone(goldenNoisePSK)
	key[31] ^= 0x01
	r := handshakeStream(t, goldenNoiseServerHello, goldenNoiseHandshakeReply)
	_, _, err := startNoiseWith(r, func([]byte) error { return nil }, key, goldenNoiseEphemeral)
	if !errors.Is(err, ErrInvalidEncryptionKey) {
		t.Fatalf("err = %v, want ErrInvalidEncryptionKey", err)
	}
	for _, form := range []string{hex(key), fmt.Sprintf("% x", key), string(key)} {
		if strings.Contains(err.Error(), form) {
			t.Errorf("error quotes the key: %q", err)
		}
	}
}

// flynn/noise has no name for Noise_NNpsk0_25519_ChaChaPoly_SHA256: the
// pattern is spelled as a base pattern plus the position of the key. The
// protocol name is hashed into the handshake, so the recorded first message
// only comes out the same when the package builds the same name.
func TestNoiseProtocolName(t *testing.T) {
	ours, err := newNoiseHandshakeState(goldenNoisePSK, goldenNoiseEphemeral)
	if err != nil {
		t.Fatal(err)
	}
	first, _, _, err := ours.WriteMessage(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, goldenNoiseClientFirst[len(noiseHello)+noiseHeaderSize+1:]) {
		t.Errorf("first handshake message = % x", first)
	}
	if got := string(noiseCipherSuite.Name()); got != "25519_ChaChaPoly_SHA256" {
		t.Errorf("cipher suite = %q", got)
	}
}

func TestNoiseTransportReadErrors(t *testing.T) {
	// tampered is a frame of the recorded session with one bit changed.
	tampered := bytes.Clone(goldenNoiseServerPing)
	tampered[10] ^= 0x01

	cases := map[string]struct {
		device string
		want   error
		text   string
	}{
		"empty":             {"", io.EOF, ""},
		"header only":       {"01 00 14", io.EOF, ""},
		"payload cut off":   {"01 00 14 20 8e f2", io.ErrUnexpectedEOF, ""},
		"tampered frame":    {hex(tampered), ErrInvalidEncryptionKey, "failed to authenticate"},
		"truncated frame":   {hex(tampered[:20]), io.ErrUnexpectedEOF, ""},
		"plaintext frame":   {"00 03 07", ErrEncryptionNotSupported, "answered in plaintext"},
		"unknown indicator": {"05 00 03 01 02 03", ErrMalformed, "indicator 0x05"},
		"frame too long":    {"01 ff ff 00", io.ErrUnexpectedEOF, ""},
		"empty frame":       {"01 00 00", ErrInvalidEncryptionKey, "failed to authenticate"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tr, _ := goldenNoiseHandshake(t, handshakeStream(t, goldenNoiseServerHello, goldenNoiseHandshakeReply))
			_, err := tr.read(bufio.NewReader(bytes.NewReader(mustHex(tc.device))))
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.text != "" && !strings.Contains(err.Error(), tc.text) {
				t.Errorf("err = %q, want it to contain %q", err, tc.text)
			}
		})
	}
}

// sealedFrame returns a frame of the device of the recorded session with
// the given plaintext inside. The device's sending key is the one the client receives
// with, so the frame is encrypted with the transport's receiving key.
func sealedFrame(t *testing.T, tr *noiseTransport, plaintext []byte) []byte {
	t.Helper()
	device := noise.UnsafeNewCipherState(noiseCipherSuite, tr.recv.UnsafeKey(), tr.recv.Nonce())
	sealed, err := device.Encrypt(nil, nil, plaintext)
	if err != nil {
		t.Fatal(err)
	}
	return append([]byte{noiseIndicator, byte(len(sealed) >> 8), byte(len(sealed))}, sealed...)
}

// Messages that are authenticated but malformed are rejected as malformed,
// not as a key problem.
func TestNoiseTransportMalformedMessages(t *testing.T) {
	for name, tc := range map[string]struct {
		plaintext []byte
		text      string
	}{
		"shorter than a header": {[]byte{0, 93, 0}, "encrypted message of 3 bytes"},
		"length beyond message": {[]byte{0, 93, 0, 10, 1, 2}, "declares 10 bytes, has 2"},
	} {
		t.Run(name, func(t *testing.T) {
			tr, _ := goldenNoiseHandshake(t, handshakeStream(t, goldenNoiseServerHello, goldenNoiseHandshakeReply))
			_, err := tr.read(bufio.NewReader(bytes.NewReader(sealedFrame(t, tr, tc.plaintext))))
			if !errors.Is(err, ErrMalformed) || !strings.Contains(err.Error(), tc.text) {
				t.Errorf("err = %v, want ErrMalformed with %q", err, tc.text)
			}
		})
	}
}

// A message that declares less than it carries ends at the declared length.
func TestNoiseTransportStopsAtDeclaredLength(t *testing.T) {
	tr, _ := goldenNoiseHandshake(t, handshakeStream(t, goldenNoiseServerHello, goldenNoiseHandshakeReply))
	f, err := tr.read(bufio.NewReader(bytes.NewReader(sealedFrame(t, tr, []byte{0, 7, 0, 2, 0xAA, 0xBB, 0xCC}))))
	if err != nil || f.typ != msgPingRequest || !bytes.Equal(f.payload, []byte{0xAA, 0xBB}) {
		t.Errorf("read = {%d, %x, %v}", f.typ, f.payload, err)
	}
}

// The largest message that fits a frame round-trips, and a larger one is
// refused before it could overflow the frame length.
func TestNoisePayloadSizeLimit(t *testing.T) {
	tr, _ := goldenNoiseHandshake(t, handshakeStream(t, goldenNoiseServerHello, goldenNoiseHandshakeReply))

	payload := bytes.Repeat([]byte{0xA5}, maxNoisePayload)
	encoded, err := tr.encode(msgBluetoothLERawAdvertisements, payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) != noiseHeaderSize+maxNoiseFrame {
		t.Errorf("frame = %d bytes, want %d", len(encoded), noiseHeaderSize+maxNoiseFrame)
	}
	// The frame was encrypted with the client's sending key; read it back
	// with a receiving state on that key.
	loopback := &noiseTransport{recv: noise.UnsafeNewCipherState(noiseCipherSuite, tr.send.UnsafeKey(), tr.send.Nonce()-1)}
	if f, err := loopback.read(bufio.NewReader(bytes.NewReader(encoded))); err != nil || !bytes.Equal(f.payload, payload) {
		t.Errorf("read = {%d, %d bytes, %v}", f.typ, len(f.payload), err)
	}

	if _, err := tr.encode(msgBluetoothLERawAdvertisements, make([]byte, maxNoisePayload+1)); !errors.Is(err, ErrMalformed) {
		t.Errorf("oversized message: err = %v, want ErrMalformed", err)
	}
	for _, typ := range []int{-1, 0x10000} {
		if _, err := tr.encode(typ, nil); !errors.Is(err, ErrMalformed) {
			t.Errorf("encode(%d): err = %v, want ErrMalformed", typ, err)
		}
	}
}

func TestParseServerHello(t *testing.T) {
	for _, tc := range []struct {
		in        string
		name, mac string
	}{
		{"test-node\x00AA:BB:CC:DD:EE:FF\x00", "test-node", "AA:BB:CC:DD:EE:FF"},
		{"node\x00", "node", ""},
		{"node", "", ""},
		{"\x00\x00", "", ""},
		{"n\x00\xff\x00", "n", "."},
		{"\x00\x00\x00", "", ""},
		{strings.Repeat("n", 100) + "\x00m\x00", strings.Repeat("n", 64), "m"},
	} {
		h := parseServerHello([]byte(tc.in))
		if h.name != tc.name || h.mac != tc.mac {
			t.Errorf("parseServerHello(%q) = {%q, %q}, want {%q, %q}", tc.in, h.name, h.mac, tc.name, tc.mac)
		}
	}
}

func TestConnectionClosed(t *testing.T) {
	for _, err := range []error{
		io.EOF, io.ErrUnexpectedEOF, syscall.ECONNRESET, syscall.EPIPE,
		fmt.Errorf("read tcp: %w", syscall.ECONNRESET),
		&net.OpError{Op: "read", Err: fmt.Errorf("connection reset: %w", syscall.ECONNRESET)},
	} {
		if !connectionClosed(err) {
			t.Errorf("connectionClosed(%v) = false", err)
		}
	}
	for _, err := range []error{
		nil, io.ErrClosedPipe, errors.New("closed"),
		&net.OpError{Op: "read", Err: os.ErrDeadlineExceeded},
	} {
		if connectionClosed(err) {
			t.Errorf("connectionClosed(%v) = true", err)
		}
	}
}

// A read timeout is reported as the connection error it is, so that the
// source retries it as a lost connection and not as a bad key.
func TestNoiseReadTimeout(t *testing.T) {
	tr, _ := goldenNoiseHandshake(t, handshakeStream(t, goldenNoiseServerHello, goldenNoiseHandshakeReply))
	_, err := tr.read(bufio.NewReader(timeoutReader{}))
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("err = %v, want a timeout", err)
	}
	if errors.Is(err, ErrInvalidEncryptionKey) || errors.Is(err, ErrHandshakeFailed) || errors.Is(err, ErrEncryptionNotSupported) {
		t.Errorf("a timeout is reported as a handshake problem: %v", err)
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("a timeout is reported as a closed connection: %v", err)
	}

	// The same during the handshake: the device stops answering after
	// its hello.
	_, _, err = startNoiseWith(bufio.NewReader(io.MultiReader(
		bytes.NewReader(goldenNoiseServerHello), timeoutReader{})),
		func([]byte) error { return nil }, goldenNoisePSK, goldenNoiseEphemeral)
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("handshake: err = %v, want a timeout", err)
	}
	if errors.Is(err, ErrInvalidEncryptionKey) || errors.Is(err, ErrHandshakeFailed) {
		t.Errorf("handshake: a timeout is reported as a key problem: %v", err)
	}
}

// shortReader returns at most n bytes per read.
type shortReader struct {
	r io.Reader
	n int
}

func (s shortReader) Read(p []byte) (int, error) {
	if len(p) > s.n {
		p = p[:s.n]
	}
	return s.r.Read(p)
}

// timeoutReader fails like a connection whose read deadline has passed.
type timeoutReader struct{}

func (timeoutReader) Read([]byte) (int, error) { return 0, timeoutError{} }

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }
