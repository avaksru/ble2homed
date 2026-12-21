// Package adv2eth receives BLE advertisements from WCHBLE2ETH firmware.
package adv2eth

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

const (
	connectTimeout = 10 * time.Second
	minBackoff     = 2 * time.Second
	maxBackoff     = 5 * time.Minute
	stableSession  = time.Minute
	queueSize      = 512
	dropLogPeriod  = 10 * time.Second
)

// Source implements source.Source for a WCHBLE2ETH TCP endpoint.
type Source struct {
	cfg    types.Adv2EthSourceConfig
	id     string
	logger zerolog.Logger
	ch     chan types.Advertisement
	stop   chan struct{}

	started sync.Once
	stopped sync.Once
	wg      sync.WaitGroup

	mu       sync.RWMutex
	closed   bool
	conn     net.Conn
	online   bool
	since    time.Time
	lastErr  string
	onChange func()

	dropped  uint64
	lastDrop time.Time
}

// New validates cfg and creates an advertisement source.
func New(cfg *types.Adv2EthSourceConfig, logger zerolog.Logger) (*Source, error) {
	if cfg == nil {
		return nil, errors.New("adv2eth: source configuration is missing")
	}
	if err := cfg.Normalize(); err != nil {
		return nil, err
	}
	name := cfg.Name
	if name == "" {
		name = cfg.Host
	}
	id := sourceID(name)
	if id == "" {
		return nil, fmt.Errorf("adv2eth: host %q has no usable characters", cfg.Host)
	}
	return &Source{
		cfg:    *cfg,
		id:     "adv2eth-" + id,
		logger: logger.With().Str("component", "adv2eth_source").Logger(),
		ch:     make(chan types.Advertisement, queueSize),
		stop:   make(chan struct{}),
	}, nil
}

func sourceID(value string) string {
	var b strings.Builder
	for i := 0; i < len(value) && b.Len() < 64; i++ {
		c := value[i]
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

// ID is the stable identifier attached to advertisements from this source.
func (s *Source) ID() string { return s.id }

// Advertisements returns the stream of received BLE advertisements.
func (s *Source) Advertisements() <-chan types.Advertisement { return s.ch }

// Start starts the reconnect loop. An unavailable board is retried in the
// background and does not prevent the daemon from starting.
func (s *Source) Start(ctx context.Context) error {
	started := false
	s.started.Do(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed {
			return
		}
		s.wg.Add(1)
		go s.run(ctx)
		started = true
	})
	if !started {
		return errors.New("adv2eth: source is already started or stopped")
	}
	return nil
}

// Stop closes the active connection and channel. It is safe to call more than once.
func (s *Source) Stop() {
	s.stopped.Do(func() {
		s.mu.Lock()
		s.closed = true
		conn := s.conn
		s.mu.Unlock()
		close(s.stop)
		if conn != nil {
			_ = conn.Close()
		}
		s.wg.Wait()
		close(s.ch)
	})
}

// OnStateChange registers fn, called after the TCP source changes state.
func (s *Source) OnStateChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// Status describes the source for status/ble.
func (s *Source) Status() types.SourceStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	name := s.cfg.Name
	if name == "" {
		name = s.cfg.Host
	}
	st := types.SourceStatus{
		ID:         s.id,
		Type:       types.SourceTypeAdv2Eth,
		Online:     s.online,
		Host:       net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port)),
		Name:       name,
		ConfigName: s.cfg.Name,
		LastError:  s.lastErr,
	}
	if !s.since.IsZero() {
		st.Since = s.since.Unix()
	}
	return st
}

// SourceConfig returns the normalized connection settings of this source.
func (s *Source) SourceConfig() types.Adv2EthSourceConfig { return s.cfg }

func (s *Source) addr() string {
	return net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
}

func (s *Source) stopping(ctx context.Context) bool {
	select {
	case <-s.stop:
		return true
	case <-ctx.Done():
		return true
	default:
		return false
	}
}

func (s *Source) run(ctx context.Context) {
	defer s.wg.Done()
	backoff := minBackoff
	for {
		if s.stopping(ctx) {
			return
		}
		startedAt := time.Now()
		err := s.session(ctx)
		if s.stopping(ctx) {
			return
		}
		if s.setOffline(err) {
			s.logger.Warn().Err(err).Str("addr", s.addr()).Msg("WCHBLE2ETH connection lost, reconnecting")
		} else {
			s.logger.Debug().Err(err).Str("addr", s.addr()).Msg("WCHBLE2ETH source remains unavailable")
		}
		timer := time.NewTimer(backoff)
		select {
		case <-timer.C:
		case <-s.stop:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return
		}
		if time.Since(startedAt) >= stableSession {
			backoff = minBackoff
		} else if backoff < maxBackoff {
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
}

func (s *Source) session(ctx context.Context) error {
	dialer := net.Dialer{Timeout: connectTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", s.addr())
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	if !s.setConn(conn) {
		_ = conn.Close()
		return errors.New("source stopped")
	}
	defer func() {
		_ = conn.Close()
		s.clearConn(conn)
	}()

	watchDone := make(chan struct{})
	defer close(watchDone)
	go s.watch(ctx, conn, watchDone)

	s.setOnline()
	s.logger.Info().Str("addr", s.addr()).Msg("Connected to WCHBLE2ETH")
	reader := bufio.NewReader(conn)
	for {
		adv, err := readAdvertisement(reader, s.id)
		if err != nil {
			return fmt.Errorf("reading advertisement: %w", err)
		}
		s.push(adv)
	}
}

func (s *Source) watch(ctx context.Context, conn net.Conn, done <-chan struct{}) {
	select {
	case <-done:
	case <-ctx.Done():
		_ = conn.Close()
	case <-s.stop:
		_ = conn.Close()
	}
}

func (s *Source) setConn(conn net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.conn = conn
	return true
}

func (s *Source) clearConn(conn net.Conn) {
	s.mu.Lock()
	if s.conn == conn {
		s.conn = nil
	}
	s.mu.Unlock()
}

func (s *Source) setOnline() {
	s.mu.Lock()
	changed := !s.online || s.lastErr != ""
	s.online, s.lastErr, s.since = true, "", time.Now()
	notify := s.onChange
	s.mu.Unlock()
	if changed && notify != nil {
		notify()
	}
}

func (s *Source) setOffline(err error) bool {
	msg := ""
	if err != nil {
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

func (s *Source) push(adv types.Advertisement) {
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
		s.logDrop()
	}
}

func (s *Source) logDrop() {
	now := time.Now()
	s.mu.Lock()
	s.dropped++
	dropped := s.dropped
	report := now.Sub(s.lastDrop) >= dropLogPeriod
	if report {
		s.lastDrop = now
	}
	s.mu.Unlock()
	if report {
		s.logger.Warn().Uint64("dropped", dropped).Msg("Advertisement queue is full, some advertisements were dropped")
	}
}

func readAdvertisement(r io.Reader, sourceID string) (types.Advertisement, error) {
	var length [1]byte
	if _, err := io.ReadFull(r, length[:]); err != nil {
		return types.Advertisement{}, err
	}
	header := make([]byte, 9)
	if _, err := io.ReadFull(r, header); err != nil {
		return types.Advertisement{}, err
	}
	raw := make([]byte, int(length[0]))
	if _, err := io.ReadFull(r, raw); err != nil {
		return types.Advertisement{}, err
	}

	addr := fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X",
		header[8], header[7], header[6], header[5], header[4], header[3])
	adv := types.Advertisement{
		Addr:     addr,
		RSSI:     int(int8(header[2])),
		Raw:      raw,
		SourceID: sourceID,
		Time:     time.Now(),
	}
	if header[0]>>4 == 0 {
		adv.AddrType = types.AddrPublic
	} else {
		adv.AddrType = types.AddrRandom
	}
	return adv, nil
}
