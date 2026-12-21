package esphome

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

// Timeouts and retry parameters of a source. Tests override the retry ones.
const (
	connectTimeout = 10 * time.Second

	// pongTimeoutFactor: the connection is considered dead when no pong
	// arrives within 4.5 keep-alive intervals (the same ratio aioesphomeapi uses).
	pongTimeoutFactor = 4.5
	// A device that asks for a longer keep-alive interval drops a silent
	// client after min(1.5 intervals, 300 s); the pong timeout follows it.
	serverPongTimeoutFactor = 1.5
	maxServerPongTimeout    = 300 * time.Second

	// disconnectGrace bounds the wait for the device's DisconnectResponse
	// before the socket is dropped.
	disconnectGrace = 2 * time.Second

	defaultMinBackoff = 2 * time.Second
	defaultMaxBackoff = 5 * time.Minute
	// A session that stayed up this long resets the backoff.
	stableSession = 60 * time.Second

	// queueSize buffers advertisements between the connection and the
	// consumer. When it is full, new advertisements are dropped instead of
	// stalling the connection: a slow consumer then lags behind by a bounded
	// time and the device, which has its own buffer, drops the rest anyway.
	queueSize       = 512
	dropLogInterval = 10 * time.Second
)

// Option tunes an ESPHomeSource when it is created with New.
type Option func(*ESPHomeSource)

// WithClientInfo sets the client description sent in HelloRequest.
func WithClientInfo(info string) Option {
	return func(s *ESPHomeSource) { s.clientInfo = info }
}

// WithDiscovered marks a source found by discovery rather than configured.
// Such a source is reported with Discovered set and gives up, instead of
// retrying, when the device turns out not to be a usable Bluetooth proxy
// or needs a key the source does not have: discovery also finds devices
// that are not meant to be sources.
func WithDiscovered() Option {
	return func(s *ESPHomeSource) { s.discovered = true }
}

// WithFailure creates a source that does not connect at all: it reports
// itself offline with err, for a discovered device that cannot be used as
// configured (for example, it needs an encryption key that is missing).
func WithFailure(err error) Option {
	return func(s *ESPHomeSource) { s.failure = err }
}

// ErrNotProxy and ErrNoKey are the reasons a discovered source gives up.
var (
	ErrNotProxy = errors.New("not a Bluetooth proxy")
	ErrNoKey    = errors.New("no key: the device uses API encryption; add its key to discovery.keys")
)

// DefaultClientInfo is the client description sent when no other is set.
const DefaultClientInfo = "ble2homed"

// ESPHomeSource receives raw BLE advertisements from an ESPHome Bluetooth
// proxy over the native API (Noise-encrypted when the source has a key) and
// implements source.Source.
//
// Start returns as soon as the reconnect loop is running: the proxy is a
// network device, so connection failures are logged and retried with backoff
// instead of failing the daemon. Advertisements carry Raw, AddrType and
// SourceID; the parsed fields are restored from Raw by source.Run.
type ESPHomeSource struct {
	cfg        types.ESPHomeSourceConfig
	clientInfo string
	logger     zerolog.Logger
	key        []byte // key of the encrypted transport; nil for a plaintext connection

	ch      chan types.Advertisement
	stop    chan struct{}
	started sync.Once
	stopped sync.Once
	wg      sync.WaitGroup // the reconnect loop

	minBackoff      time.Duration
	maxBackoff      time.Duration
	stableSession   time.Duration
	disconnectGrace time.Duration
	pongFactor      float64 // timeouts without a pong, in keep-alive intervals

	discovered bool  // found by discovery; see WithDiscovered
	failure    error // see WithFailure

	mu       sync.RWMutex
	closed   bool
	name     string // resolved source ID
	info     DeviceInfo
	hello    HelloResponse
	dropped  int
	lastDrop time.Time

	online   bool      // a session is subscribed to advertisements
	gaveUp   bool      // the reconnect loop ended for good (discovered sources)
	since    time.Time // last change of online
	lastErr  string    // why the last session ended or failed
	onChange func()
}

// New creates a source for one proxy. The configuration is normalized
// (defaults filled in) and validated.
func New(cfg *types.ESPHomeSourceConfig, logger zerolog.Logger, opts ...Option) (*ESPHomeSource, error) {
	if cfg == nil {
		return nil, errors.New("esphome: source configuration is missing")
	}
	if err := cfg.Normalize(); err != nil {
		return nil, err
	}
	key, err := cfg.EncryptionKey()
	if err != nil {
		return nil, fmt.Errorf("esphome source %q: %w", cfg.Host, err)
	}

	s := &ESPHomeSource{
		cfg:             *cfg,
		key:             key,
		clientInfo:      DefaultClientInfo,
		logger:          logger,
		ch:              make(chan types.Advertisement, queueSize),
		stop:            make(chan struct{}),
		minBackoff:      defaultMinBackoff,
		maxBackoff:      defaultMaxBackoff,
		stableSession:   stableSession,
		disconnectGrace: disconnectGrace,
		pongFactor:      pongTimeoutFactor,
	}
	for _, opt := range opts {
		opt(s)
	}
	if cfg.Name != "" {
		s.name = SourceID(cfg.Name)
	}
	return s, nil
}

// SourceID turns a device or configured name into an identifier that is safe
// in logs, MQTT topics and JSON: lower case ASCII letters, digits, '-' and '_'.
func SourceID(name string) string {
	var b strings.Builder
	for i := 0; i < len(name) && b.Len() < 64; i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
			b.WriteByte(c)
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c + 'a' - 'A')
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// ID is the identifier of the source: the configured name, or the name the
// device reports once connected.
func (s *ESPHomeSource) ID() string {
	if s.cfg.Name != "" {
		return s.name
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lockedName()
}

// Advertisements is the channel of received advertisements.
func (s *ESPHomeSource) Advertisements() <-chan types.Advertisement { return s.ch }

// Start begins connecting to the proxy. An unreachable proxy is not an error.
func (s *ESPHomeSource) Start(ctx context.Context) error {
	var running bool
	s.started.Do(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed {
			return
		}
		s.wg.Add(1)
		go s.run(ctx)
		running = true
	})
	if !running {
		return errors.New("esphome: source is already started or stopped")
	}
	return nil
}

// Stop closes the connection and the channel. It blocks until the reconnect
// loop has exited, so no advertisement is sent after it returns. Calling it
// more than once is safe.
func (s *ESPHomeSource) Stop() {
	s.stopped.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		close(s.stop)
		s.wg.Wait()
		close(s.ch)
	})
}

func (s *ESPHomeSource) addr() string {
	return net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
}

func (s *ESPHomeSource) lockedName() string {
	if s.name != "" {
		return s.name
	}
	return "esphome-" + s.cfg.Host
}

func (s *ESPHomeSource) stopping(ctx context.Context) bool {
	select {
	case <-s.stop:
		return true
	case <-ctx.Done():
		return true
	default:
		return false
	}
}

// run keeps a session alive until the source is stopped or ctx is cancelled.
func (s *ESPHomeSource) run(ctx context.Context) {
	defer s.wg.Done()
	if s.failure != nil {
		s.giveUp(s.failure)
		return
	}
	backoff := s.minBackoff
	for {
		if s.stopping(ctx) {
			return
		}
		up := time.Now()
		err := s.session(ctx)
		if s.stopping(ctx) {
			return
		}
		if s.discovered {
			switch {
			case errors.Is(err, ErrNoRawAdvertisements):
				s.giveUp(fmt.Errorf("%w: %w", ErrNotProxy, err))
				return
			case errors.Is(err, ErrEncryptedTransport):
				s.giveUp(ErrNoKey)
				return
			}
		}
		if s.setOffline(err) {
			s.logDisconnect(err)
		} else {
			s.logger.Debug().Err(err).Str("addr", s.addr()).Msg("ESPHome proxy still unavailable")
		}
		select {
		case <-time.After(backoff):
		case <-s.stop:
			return
		case <-ctx.Done():
			return
		}
		// A session that worked for a while starts the backoff anew.
		if time.Since(up) >= s.stableSession {
			backoff = s.minBackoff
		} else {
			backoff = min(2*backoff, s.maxBackoff)
		}
	}
}

// setOffline records the end of a session (or a failed attempt) and
// notifies about it if the state or the error changed.
// It reports whether anything changed, so that a proxy that stays
// unreachable is logged once instead of at every attempt.
func (s *ESPHomeSource) setOffline(err error) bool {
	msg := ""
	if err != nil && !errors.Is(err, errDisconnectAcknowledged) {
		msg = err.Error()
	}
	s.mu.Lock()
	changed := s.online || msg != s.lastErr
	if s.online || s.since.IsZero() {
		s.since = time.Now()
	}
	s.online, s.lastErr = false, msg
	notify := s.onChange
	s.mu.Unlock()
	if changed && notify != nil {
		notify()
	}
	return changed
}

// giveUp ends the reconnect loop of a discovered source for good: the
// source stays in the list, offline with err, and is not retried.
func (s *ESPHomeSource) giveUp(err error) {
	s.mu.Lock()
	s.gaveUp = true
	s.mu.Unlock()
	s.setOffline(err)
	s.logger.Info().Str("addr", s.addr()).Str("device", s.ID()).Str("reason", err.Error()).
		Msg("Discovered ESPHome device is not used as a source")
}

// GaveUp reports whether the source stopped trying to connect (only a
// discovered source does, see WithDiscovered).
func (s *ESPHomeSource) GaveUp() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.gaveUp
}

// Online reports whether a session is subscribed to advertisements.
func (s *ESPHomeSource) Online() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.online
}

// Host is the configured address of the proxy, without the port.
func (s *ESPHomeSource) Host() string { return s.cfg.Host }

// SourceConfig returns the normalized connection settings of this source.
func (s *ESPHomeSource) SourceConfig() types.ESPHomeSourceConfig { return s.cfg }

// DeviceMAC is the network MAC address the device reported in its last
// DeviceInfo, as sent ("AA:BB:..."); empty before the first connection.
func (s *ESPHomeSource) DeviceMAC() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.info.MACAddress
}

// OnStateChange registers fn, called after the proxy connected or
// disconnected, or the reason of failed connection attempts changed.
// It implements source.StateNotifier and must be called before Start.
func (s *ESPHomeSource) OnStateChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// Status describes the proxy for status/ble; it implements
// source.StatusReporter.
func (s *ESPHomeSource) Status() types.SourceStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := types.SourceStatus{
		ID:            s.lockedName(),
		Type:          types.SourceTypeESPHome,
		Online:        s.online,
		Host:          s.addr(),
		Name:          s.info.Name,
		ConfigName:    s.cfg.Name,
		Version:       s.info.ESPHomeVersion,
		Model:         s.info.Model,
		FeatureFlags:  s.info.BluetoothProxyFeatureFlags,
		Encrypted:     len(s.key) > 0,
		KeyConfigured: s.cfg.Key != "",
		Keepalive:     s.cfg.Keepalive,
		PassiveScan:   s.cfg.PassiveScan,
		LastError:     s.lastErr,
		Discovered:    s.discovered,
	}
	if st.Version == "" {
		st.Version = s.hello.ServerInfo
	}
	if !s.since.IsZero() {
		st.Since = s.since.Unix()
	}
	return st
}

// logDisconnect reports why a session ended; a clean disconnect requested by
// this side is not worth a warning.
func (s *ESPHomeSource) logDisconnect(err error) {
	switch {
	case err == nil, errors.Is(err, errDisconnectAcknowledged):
		s.logger.Debug().Str("addr", s.addr()).Msg("ESPHome connection closed")
	case errors.Is(err, ErrMalformed), errors.Is(err, ErrEncryptedTransport),
		errors.Is(err, ErrNoRawAdvertisements), errors.Is(err, ErrUnsupportedAPIVersion),
		errors.Is(err, ErrInvalidEncryptionKey), errors.Is(err, ErrEncryptionNotSupported),
		errors.Is(err, ErrHandshakeFailed):
		s.logger.Error().Err(err).Str("addr", s.addr()).Msg("ESPHome proxy is not usable, retrying")
	default:
		s.logger.Warn().Err(err).Str("addr", s.addr()).Msg("ESPHome connection lost, reconnecting")
	}
}

// errDisconnectAcknowledged ends a session after the device confirmed our
// DisconnectRequest.
var errDisconnectAcknowledged = errors.New("esphome: disconnect confirmed")

// session opens a connection, subscribes to raw advertisements and reads
// them until the connection fails or the source is stopped.
func (s *ESPHomeSource) session(ctx context.Context) error {
	dialer := net.Dialer{Timeout: connectTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", s.addr())
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	c := newClient(conn)
	defer c.Close()

	// Closing the socket is what unblocks a pending read, so stopping the
	// source and cancelling ctx both end in c.Close().
	watchDone := make(chan struct{})
	defer close(watchDone)
	go s.watch(ctx, c, watchDone)

	if err := c.setReadDeadline(time.Now().Add(handshakeTimeout)); err != nil {
		return err
	}

	transport := "plaintext"
	if len(s.key) > 0 {
		if _, err := c.encrypt(s.key); err != nil {
			return err
		}
		transport = "noise"
	}

	hello, err := c.hello(s.clientInfo)
	if err != nil {
		return err
	}
	if hello.APIMajor != apiVersionMajor {
		return fmt.Errorf("%w: device reports API %d.%d", ErrUnsupportedAPIVersion, hello.APIMajor, hello.APIMinor)
	}
	info, err := c.deviceInfo()
	if err != nil {
		return err
	}
	if info.BluetoothProxyFeatureFlags&FeatureRawAdvertisements == 0 {
		// Keep what the device is, for the status list.
		s.mu.Lock()
		s.info, s.hello = info, hello
		s.mu.Unlock()
		return fmt.Errorf("%w (feature flags 0x%X)", ErrNoRawAdvertisements, info.BluetoothProxyFeatureFlags)
	}
	mode := ScannerModeActive
	if s.cfg.PassiveScan {
		mode = ScannerModePassive
	}
	if info.BluetoothProxyFeatureFlags&FeatureStateAndMode != 0 {
		if err := c.setScannerMode(mode); err != nil {
			return fmt.Errorf("setting scanner mode: %w", err)
		}
	}
	if err := c.subscribeRaw(); err != nil {
		return fmt.Errorf("subscribing to advertisements: %w", err)
	}
	if err := c.setReadDeadline(time.Time{}); err != nil {
		return err
	}

	s.mu.Lock()
	s.name, s.hello, s.info = s.resolveName(hello, info), hello, info
	s.online, s.since, s.lastErr = true, time.Now(), ""
	notify := s.onChange
	s.mu.Unlock()
	if notify != nil {
		notify()
	}

	event := s.logger.Info().Str("addr", s.addr()).Str("device", s.ID()).
		Str("api", fmt.Sprintf("%d.%d", hello.APIMajor, hello.APIMinor)).
		Uint32("feature_flags", info.BluetoothProxyFeatureFlags).
		Str("transport", transport)
	if v := info.ESPHomeVersion; v != "" {
		event = event.Str("version", v)
	} else {
		event = event.Str("version", hello.ServerInfo)
	}
	if v := info.Model; v != "" {
		event = event.Str("model", v)
	}
	if v := info.BluetoothMACAddress; v != "" {
		event = event.Str("bt_mac", v)
	}
	event.Msg("Connected to ESPHome Bluetooth proxy")

	interval, timeout := keepaliveTimings(s.cfg.PingInterval(), hello, s.pongFactor)
	return s.readLoop(c, interval, timeout)
}

// resolveName picks the source ID: the configured name, else the name the
// device reports in the hello (its hostname), else its DeviceInfo name.
func (s *ESPHomeSource) resolveName(hello HelloResponse, info DeviceInfo) string {
	if s.cfg.Name != "" {
		return s.name
	}
	if id := SourceID(hello.Name); id != "" {
		return id
	}
	if id := SourceID(info.Name); id != "" {
		return id
	}
	return ""
}

// keepaliveTimings returns the ping interval and the time without a pong
// after which the connection is considered dead. A device that asks for a
// longer interval gets it: pinging more often would only wake it up.
func keepaliveTimings(keepalive time.Duration, hello HelloResponse, factor float64) (interval, timeout time.Duration) {
	interval = keepalive
	timeout = time.Duration(float64(keepalive) * factor)
	if server := time.Duration(hello.KeepaliveSeconds) * time.Second; server > interval {
		interval = server
		if t := min(time.Duration(float64(server)*serverPongTimeoutFactor), maxServerPongTimeout); t > timeout {
			timeout = t
		}
	}
	return interval, timeout
}

// watch closes the connection when the source is stopped or ctx is
// cancelled, which ends the session.
func (s *ESPHomeSource) watch(ctx context.Context, c *client, done <-chan struct{}) {
	select {
	case <-done:
	case <-ctx.Done():
		s.disconnect(c)
	case <-s.stop:
		s.disconnect(c)
	}
}

// disconnect asks the device to close the connection, as the protocol
// expects, and drops the socket if there is no answer within the grace period.
func (s *ESPHomeSource) disconnect(c *client) {
	_ = c.send(msgDisconnectRequest, nil)
	time.AfterFunc(s.disconnectGrace, func() { _ = c.Close() })
}

// readLoop answers pings and forwards advertisement batches until the
// connection fails. It sends a ping every interval and closes the connection
// when no pong has arrived for timeout.
func (s *ESPHomeSource) readLoop(c *client, interval, timeout time.Duration) error {
	var (
		mu       sync.Mutex
		lastPong = time.Now()
		timedOut bool
	)
	keepaliveDone := make(chan struct{})
	defer close(keepaliveDone)
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-keepaliveDone:
				return
			case <-ticker.C:
				mu.Lock()
				idle := time.Since(lastPong)
				mu.Unlock()
				if idle > timeout {
					mu.Lock()
					timedOut = true
					mu.Unlock()
					_ = c.Close()
					return
				}
				if err := c.send(msgPingRequest, nil); err != nil {
					_ = c.Close()
					return
				}
			}
		}
	}()

	for {
		f, err := c.read()
		if err != nil {
			mu.Lock()
			timedOutNow := timedOut
			mu.Unlock()
			if timedOutNow {
				return fmt.Errorf("no ping response for %s, connection assumed dead", timeout)
			}
			return fmt.Errorf("read: %w", err)
		}
		switch f.typ {
		case msgBluetoothLERawAdvertisements:
			ads, err := decodeRawAdvertisements(f.payload)
			if err != nil {
				// One bad batch is not a reason to drop the connection.
				s.logger.Warn().Err(err).Msg("Malformed advertisement batch skipped")
				continue
			}
			s.push(ads)
		case msgPingRequest:
			if err := c.send(msgPingResponse, nil); err != nil {
				return fmt.Errorf("answering ping: %w", err)
			}
		case msgPingResponse:
			mu.Lock()
			lastPong = time.Now()
			mu.Unlock()
		case msgDisconnectRequest:
			_ = c.send(msgDisconnectResponse, nil)
			return ErrDisconnectedByDevice
		case msgDisconnectResponse:
			return errDisconnectAcknowledged
		}
	}
}

// push converts a batch into advertisements and queues them.
func (s *ESPHomeSource) push(ads []RawAdvertisement) {
	now := time.Now()
	id := s.ID()
	for _, a := range ads {
		adv := types.Advertisement{
			Addr:     macString(a.Address),
			RSSI:     int(a.RSSI),
			Raw:      a.Data,
			SourceID: id,
			Time:     now,
		}
		if a.AddressType != addressTypePublic {
			adv.AddrType = types.AddrRandom
		}
		s.mu.RLock()
		if s.closed {
			s.mu.RUnlock()
			return
		}
		select {
		case s.ch <- adv:
			s.mu.RUnlock()
		default:
			s.mu.RUnlock()
			s.countDrop(now)
		}
	}
}

// countDrop keeps the number of dropped advertisements and logs it at most
// once per dropLogInterval.
func (s *ESPHomeSource) countDrop(now time.Time) {
	s.mu.Lock()
	s.dropped++
	n := s.dropped
	report := now.Sub(s.lastDrop) >= dropLogInterval
	if report {
		s.lastDrop = now
	}
	s.mu.Unlock()
	if report {
		s.logger.Warn().Int("dropped", n).Msg("Advertisement queue is full, some advertisements were dropped")
	}
}

// addressTypePublic is the Bluetooth Core value of a public address;
// random and resolvable private addresses use the other values.
const addressTypePublic = 0

// macString formats a MAC address the way the local adapter does:
// upper case hex with colons.
func macString(addr uint64) string {
	const digits = "0123456789ABCDEF"
	b := make([]byte, 17)
	for i := 0; i < 6; i++ {
		v := byte(addr >> uint(8*(5-i)))
		b[3*i] = digits[v>>4]
		b[3*i+1] = digits[v&0x0F]
		if i < 5 {
			b[3*i+2] = ':'
		}
	}
	return string(b)
}
