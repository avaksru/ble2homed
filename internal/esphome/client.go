package esphome

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// Timeouts of the plaintext connection.
const (
	writeTimeout = 10 * time.Second
	// handshakeTimeout bounds the whole Hello → DeviceInfo exchange.
	handshakeTimeout = 20 * time.Second
)

// ErrDisconnectedByDevice is returned when the device asks to close the connection.
var ErrDisconnectedByDevice = errors.New("esphome: device requested disconnect")

// transport is the framing of one connection: the plaintext native API or
// the Noise-encrypted one. Messages are written whole, so that each frame
// reaches the device in one piece.
type transport interface {
	// read decodes one message frame.
	read(r *bufio.Reader) (frame, error)
	// encode returns the wire form of one message.
	encode(typ int, payload []byte) ([]byte, error)
}

// plainTransport is the framing of api.proto: a zero byte, the varint length
// of the message, its varint type and the message itself.
type plainTransport struct{}

func (plainTransport) read(r *bufio.Reader) (frame, error) {
	f, err := readFrame(r)
	if !errors.Is(err, ErrEncryptedTransport) {
		return f, err
	}
	return frame{}, encryptedRefusal(r)
}

// encryptedRefusal explains the frame of a device that requires encryption:
// it rejects the plaintext connection with a handshake frame whose reason
// names the problem, and closes the connection.
func encryptedRefusal(r *bufio.Reader) error {
	// readFrame consumed the indicator of the frame.
	payload, err := readNoisePayload(r, maxNoiseHandshakeFrame)
	if err != nil || len(payload) == 0 || payload[0] != handshakeReject {
		return fmt.Errorf("%w: device rejected the plaintext connection", ErrEncryptedTransport)
	}
	return fmt.Errorf("%w: device rejected the plaintext connection (%s)", ErrEncryptedTransport, printable(payload[1:]))
}

func (plainTransport) encode(typ int, payload []byte) ([]byte, error) {
	return appendFrame(make([]byte, 0, len(payload)+16), typ, payload), nil
}

// client is one connection to a native API endpoint, plaintext or
// encrypted. Reads are done by a single goroutine; writes are serialized by
// a mutex so that keep-alive pings and pong replies never interleave.
type client struct {
	conn net.Conn
	r    *bufio.Reader
	wmu  sync.Mutex
	tr   transport
}

func newClient(conn net.Conn) *client {
	return &client{conn: conn, r: bufio.NewReaderSize(conn, 8192), tr: plainTransport{}}
}

// send writes one message frame.
func (c *client) send(typ int, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.writeMsg(typ, payload)
}

// writeMsg encodes and writes one message. The caller holds wmu.
func (c *client) writeMsg(typ int, payload []byte) error {
	buf, err := c.tr.encode(typ, payload)
	if err != nil {
		return err
	}
	return c.writeRaw(buf)
}

// writeRaw writes one block to the connection. The caller holds wmu.
func (c *client) writeRaw(buf []byte) error {
	if err := c.conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	_, err := c.conn.Write(buf)
	return err
}

// read reads one message frame.
func (c *client) read() (frame, error) {
	return c.tr.read(c.r)
}

// encrypt switches the connection to the Noise-encrypted transport by
// running the handshake; the messages that follow are encrypted. key is the
// 32-byte pre-shared key of the device.
func (c *client) encrypt(key []byte) (serverHello, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	tr, hello, err := startNoise(c.r, c.writeRaw, key)
	if err != nil {
		return hello, err
	}
	c.tr = tr
	return hello, nil
}

// Close closes the connection; further reads fail and sends return an error.
// It is safe to call more than once and from any goroutine.
func (c *client) Close() error {
	return c.conn.Close()
}

// setReadDeadline sets the deadline of the next reads; zero time clears it.
func (c *client) setReadDeadline(t time.Time) error {
	return c.conn.SetReadDeadline(t)
}

// await reads frames until one of type want arrives and returns its payload.
// A ping from the device is answered on the way: the device may send log
// lines or state updates before the reply, and other types are skipped.
func (c *client) await(want int) ([]byte, error) {
	for {
		f, err := c.read()
		if err != nil {
			return nil, err
		}
		switch f.typ {
		case want:
			return f.payload, nil
		case msgPingRequest:
			if err := c.send(msgPingResponse, nil); err != nil {
				return nil, err
			}
		case msgDisconnectRequest:
			_ = c.send(msgDisconnectResponse, nil)
			return nil, ErrDisconnectedByDevice
		}
	}
}

// hello performs the client hello and returns the device's answer.
func (c *client) hello(clientInfo string) (HelloResponse, error) {
	if err := c.send(msgHelloRequest, helloRequest(clientInfo)); err != nil {
		return HelloResponse{}, fmt.Errorf("sending hello: %w", err)
	}
	payload, err := c.await(msgHelloResponse)
	if err != nil {
		return HelloResponse{}, fmt.Errorf("waiting for hello: %w", err)
	}
	return decodeHelloResponse(payload)
}

// deviceInfo fetches DeviceInfoResponse.
func (c *client) deviceInfo() (DeviceInfo, error) {
	if err := c.send(msgDeviceInfoRequest, nil); err != nil {
		return DeviceInfo{}, fmt.Errorf("sending device info request: %w", err)
	}
	payload, err := c.await(msgDeviceInfoResponse)
	if err != nil {
		return DeviceInfo{}, fmt.Errorf("waiting for device info: %w", err)
	}
	return decodeDeviceInfo(payload)
}

// subscribeRaw asks the device for raw advertisement batches.
func (c *client) subscribeRaw() error {
	return c.send(msgSubscribeBluetoothLEAdvertisements, subscribeRawRequest())
}

// setScannerMode switches the scanner of the device between active and passive.
func (c *client) setScannerMode(mode uint32) error {
	return c.send(msgBluetoothScannerSetMode, scannerModeRequest(mode))
}
