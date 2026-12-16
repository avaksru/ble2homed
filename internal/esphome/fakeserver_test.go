package esphome

import (
	"bufio"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/flynn/noise"
)

// fakeProxy is a minimal ESPHome native API server, plaintext or encrypted.
// It answers the handshake of every connection (a numbered "session"),
// subscribes the client to raw advertisements and runs a per-session script
// once the subscription arrived. The message encoding is the package's own;
// it is checked against the protobuf reference output in the codec tests.
type fakeProxy struct {
	ln        net.Listener
	name      string
	features  uint32
	apiMajor  uint32
	keepalive uint32 // HelloResponse.keepalive_interval
	preamble  byte   // first byte sent; 0x01 imitates an encrypted device

	// key turns the proxy into an encrypted one: every session starts
	// with the Noise handshake, and a plaintext client is refused.
	// deviceName and deviceMAC go into its hello; a plaintext proxy (no
	// key) drops a client that sends an encrypted hello.
	key        []byte
	deviceName string
	deviceMAC  string

	mu          sync.Mutex
	sessions    int
	received    [][]int  // message types of every session, in order
	modes       []uint32 // scanner modes requested
	disconnects int      // DisconnectRequests received

	// Scripts; both are indexed by session number and optional.
	answerPings []bool            // answer a ping with a pong
	afterSub    []func(*fakeConn) // run after the subscribe
}

// newFakeProxy fills in the defaults. Scripts are set on the returned value
// before start opens the listener.
func newFakeProxy(t *testing.T, p *fakeProxy) *fakeProxy {
	t.Helper()
	if p.apiMajor == 0 {
		p.apiMajor = 1
	}
	if p.features == 0 {
		p.features = 0x7F
	}
	t.Cleanup(func() {
		if p.ln != nil {
			_ = p.ln.Close()
		}
	})
	return p
}

// start listens on a loopback port and serves every connection.
func (p *fakeProxy) start(t *testing.T) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p.ln = ln
	go func() {
		for n := 0; ; n++ {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			p.sessions = n + 1
			pong := n >= len(p.answerPings) || p.answerPings[n]
			var hook func(*fakeConn)
			if n < len(p.afterSub) {
				hook = p.afterSub[n]
			}
			p.received = append(p.received, nil)
			p.mu.Unlock()
			go p.serve(conn, n, pong, hook)
		}
	}()
}

func (p *fakeProxy) addr() string { return p.ln.Addr().String() }

func (p *fakeProxy) record(n, typ int) {
	p.mu.Lock()
	p.received[n] = append(p.received[n], typ)
	p.mu.Unlock()
}

// types returns the message types the server received in session n.
func (p *fakeProxy) types(n int) []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n >= len(p.received) {
		return nil
	}
	return append([]int(nil), p.received[n]...)
}

func (p *fakeProxy) sessionCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sessions
}

func (p *fakeProxy) scannerModes() []uint32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]uint32(nil), p.modes...)
}

func (p *fakeProxy) disconnectCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.disconnects
}

// waitFor polls cond until it holds.
func (p *fakeProxy) waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	t.Fatalf("timed out waiting for %s (sessions=%d, received=%v)", what, p.sessions, p.received)
}

// serve handles one connection until it closes.
func (p *fakeProxy) serve(conn net.Conn, n int, pong bool, hook func(*fakeConn)) {
	defer conn.Close()
	if p.preamble != 0 {
		_, _ = conn.Write([]byte{p.preamble, 0x00, 0x04})
		return
	}
	r := bufio.NewReader(conn)
	c := &fakeConn{conn: conn}
	if p.key != nil && !p.acceptNoise(r, c) {
		return
	}
	for {
		f, err := readMessage(r, c)
		if err != nil {
			return
		}
		p.record(n, f.typ)
		switch f.typ {
		case msgHelloRequest:
			var e encoder
			e.uint32(1, p.apiMajor)
			e.uint32(2, 20)
			e.str(3, "2026.12.0")
			e.str(4, p.name)
			e.uint32(5, p.keepalive)
			if err := c.write(msgHelloResponse, e.buf); err != nil {
				return
			}
		case msgDeviceInfoRequest:
			var e encoder
			e.str(2, p.name)
			e.str(3, "AC:BC:32:89:0E:A9")
			e.str(4, "2026.12.0")
			e.str(6, "esp32dev")
			e.uint32(15, p.features)
			e.str(18, "AC:BC:32:89:0E:AA")
			if err := c.write(msgDeviceInfoResponse, e.buf); err != nil {
				return
			}
		case msgSubscribeBluetoothLEAdvertisements:
			// BluetoothScannerStateResponse: state RUNNING, mode ACTIVE.
			if err := c.write(126, []byte{0x08, 0x02, 0x10, 0x01}); err != nil {
				return
			}
			if hook != nil {
				go hook(c)
			}
		case msgBluetoothScannerSetMode:
			mode := uint32(0)
			if len(f.payload) == 2 {
				mode = uint32(f.payload[1])
			}
			p.mu.Lock()
			p.modes = append(p.modes, mode)
			p.mu.Unlock()
		case msgPingRequest:
			if pong {
				if err := c.write(msgPingResponse, nil); err != nil {
					return
				}
			}
		case msgDisconnectRequest:
			_ = c.write(msgDisconnectResponse, nil)
			p.mu.Lock()
			p.disconnects++
			p.mu.Unlock()
			return
		}
	}
}

// acceptNoise runs the device's side of the Noise handshake with the key of
// the proxy. It returns false when the client is refused, after the frame a
// device sends in that case.
func (p *fakeProxy) acceptNoise(r *bufio.Reader, c *fakeConn) bool {
	// The client hello comes first; a plaintext client is rejected.
	var hello [noiseHeaderSize]byte
	if _, err := io.ReadFull(r, hello[:]); err != nil {
		return false
	}
	if hello[0] != noiseIndicator {
		_, _ = c.raw(noiseWire(append([]byte{handshakeReject}, "Bad indicator byte"...)...))
		return false
	}

	// The server hello: the protocol, then the name and the MAC, each
	// ended by a zero byte.
	name, mac := p.deviceName, p.deviceMAC
	if name == "" {
		name = p.name
	}
	helloMsg := append([]byte{0x01}, name...)
	helloMsg = append(append(append(helloMsg, 0), mac...), 0)
	if _, err := c.raw(noiseWire(helloMsg...)); err != nil {
		return false
	}

	first, err := readNoiseFrame(r, maxNoiseHandshakeFrame)
	if err != nil || len(first) == 0 || first[0] != handshakeOK {
		_, _ = c.raw(noiseWire(append([]byte{handshakeReject}, "Bad handshake error byte"...)...))
		return false
	}
	hs, err := noise.NewHandshakeState(noise.Config{
		CipherSuite:           noiseCipherSuite,
		Pattern:               noise.HandshakeNN,
		PresharedKeyPlacement: 0,
		PresharedKey:          p.key,
		Initiator:             false,
		Prologue:              noisePrologue,
	})
	if err != nil {
		return false
	}
	if _, _, _, err := hs.ReadMessage(nil, first[1:]); err != nil {
		// The frame devices send when the key of the client does not match.
		_, _ = c.raw(noiseWire(append([]byte{handshakeReject}, "Handshake MAC failure"...)...))
		return false
	}
	// The two cipher states are always returned as "initiator to responder,
	// responder to initiator", whoever completes the handshake.
	reply, fromClient, toClient, err := hs.WriteMessage(nil, nil)
	if err != nil {
		return false
	}
	if _, err := c.raw(noiseWire(append([]byte{handshakeOK}, reply...)...)); err != nil {
		return false
	}
	c.tr = &noiseTransport{send: toClient, recv: fromClient}
	return true
}

// readMessage reads one message frame in the framing of the connection.
func readMessage(r *bufio.Reader, c *fakeConn) (frame, error) {
	if c.tr != nil {
		return c.tr.read(r)
	}
	return readFrame(r)
}

// fakeConn is the server side of one connection.
type fakeConn struct {
	conn net.Conn
	tr   transport // nil while the connection is plaintext
	mu   sync.Mutex
}

func (c *fakeConn) write(typ int, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var buf []byte
	var err error
	if c.tr != nil {
		if buf, err = c.tr.encode(typ, payload); err != nil {
			return err
		}
	} else {
		buf = appendFrame(nil, typ, payload)
	}
	_, err = c.conn.Write(buf)
	return err
}

// raw writes bytes to the connection as they are.
func (c *fakeConn) raw(buf []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn.Write(buf)
}

func (c *fakeConn) ping() error { return c.write(msgPingRequest, nil) }

// closeNow drops the connection without a disconnect handshake, as a
// rebooting device would.
func (c *fakeConn) closeNow() { _ = c.conn.Close() }

// sendAdverts emits one BluetoothLERawAdvertisementsResponse.
func (c *fakeConn) sendAdverts(ads ...RawAdvertisement) error {
	var e encoder
	for _, a := range ads {
		var m encoder
		m.uint(1, a.Address)
		m.sint32(2, a.RSSI)
		m.uint32(3, a.AddressType)
		m.bytes(4, a.Data)
		e.bytes(1, m.buf)
	}
	return c.write(msgBluetoothLERawAdvertisements, e.buf)
}

// sendMalformedAdverts emits a batch whose length fields are broken.
func (c *fakeConn) sendMalformedAdverts() error {
	return c.write(msgBluetoothLERawAdvertisements, mustHex("0a 10 08 39"))
}
