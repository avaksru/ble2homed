package ble

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

// LocalSourceID — SourceID реклам, принятых локальным адаптером.
const LocalSourceID = "local"

const localQueueSize = 256

// LocalSource — локальный BLE-адаптер как источник реклам.
type LocalSource struct {
	scannerMu sync.RWMutex
	scanner   *Scanner
	config    types.BLEConfig
	logger    zerolog.Logger
	ctx       context.Context
	started   bool

	ch   chan types.Advertisement
	stop chan struct{}

	mu       sync.RWMutex
	closed   bool
	lastErr  string
	onChange func()

	stopped sync.Once
	since   atomic.Int64
}

// NewLocalSource creates the local source. A disabled adapter does not touch
// the Bluetooth stack until it is enabled from the source card.
func NewLocalSource(config *types.BLEConfig, logger zerolog.Logger) (*LocalSource, error) {
	if config == nil {
		return nil, errors.New("BLE config is missing")
	}
	cfg := cloneBLEConfig(*config)
	var scanner *Scanner
	var err error
	if localAdapterEnabled(cfg) {
		scanner, err = NewScanner(&cfg, logger)
		if err != nil {
			return nil, err
		}
	}
	l := newLocalSource(scanner)
	l.config = cfg
	l.logger = logger
	return l, nil
}

func newLocalSource(scanner *Scanner) *LocalSource {
	l := &LocalSource{
		scanner: scanner,
		ch:      make(chan types.Advertisement, localQueueSize),
		stop:    make(chan struct{}),
	}
	if scanner != nil {
		l.logger = scanner.logger
		if scanner.config != nil {
			l.config = cloneBLEConfig(*scanner.config)
		}
	}
	return l
}

func cloneBLEConfig(config types.BLEConfig) types.BLEConfig {
	if config.Enabled != nil {
		enabled := *config.Enabled
		config.Enabled = &enabled
	}
	config.FilterMACs = append([]string(nil), config.FilterMACs...)
	config.ITAGNames = append([]string(nil), config.ITAGNames...)
	return config
}

func localAdapterEnabled(config types.BLEConfig) bool {
	return config.Enabled == nil || *config.Enabled
}

// ID — идентификатор источника.
func (l *LocalSource) ID() string { return LocalSourceID }

// Advertisements — канал принятых реклам.
func (l *LocalSource) Advertisements() <-chan types.Advertisement { return l.ch }

// Start starts scanning when the adapter is enabled. A disabled adapter stays
// available as a configurable source without starting a scan.
func (l *LocalSource) Start(ctx context.Context) error {
	l.scannerMu.Lock()
	defer l.scannerMu.Unlock()

	l.mu.RLock()
	closed := l.closed
	l.mu.RUnlock()
	if closed {
		return errors.New("local BLE source is stopped")
	}
	if l.started {
		return errors.New("local BLE source is already started")
	}
	l.started = true
	l.ctx = ctx
	l.since.Store(time.Now().Unix())
	if !localAdapterEnabled(l.config) {
		return nil
	}
	if err := l.ensureScanner(); err != nil {
		l.started = false
		l.lastErr = err.Error()
		return err
	}
	if err := l.startScanner(); err != nil {
		l.started = false
		l.lastErr = err.Error()
		return err
	}
	l.lastErr = ""
	return nil
}

func (l *LocalSource) ensureScanner() error {
	if l.scanner != nil {
		return nil
	}
	scanner, err := NewScanner(&l.config, l.logger)
	if err != nil {
		return err
	}
	l.scanner = scanner
	return nil
}

func (l *LocalSource) startScanner() error {
	l.scanner.config = &l.config
	l.scanner.SetAdvertisementHandler(func(adv types.Advertisement) { l.push(l.ctx, adv) })
	return l.scanner.Start(l.ctx)
}

// UpdateConfig changes local scan settings without restarting the daemon.
func (l *LocalSource) UpdateConfig(config types.BLEConfig) error {
	if config.ScanInterval < 0 || config.RestartPause < 0 {
		return errors.New("scan interval and restart pause must be zero or greater")
	}
	config = cloneBLEConfig(config)

	l.scannerMu.Lock()
	l.mu.RLock()
	closed := l.closed
	l.mu.RUnlock()
	if closed {
		l.scannerMu.Unlock()
		return errors.New("local BLE source is stopped")
	}

	wasStarted := l.started
	if l.scanner != nil && l.scanner.IsRunning() {
		l.scanner.Stop()
	}
	previous := cloneBLEConfig(l.config)
	l.config = config
	if l.scanner != nil {
		l.scanner.config = &l.config
	}
	if localAdapterEnabled(l.config) {
		if err := l.ensureScanner(); err != nil {
			l.config = previous
			if l.scanner != nil {
				l.scanner.config = &l.config
			}
			l.lastErr = err.Error()
			l.scannerMu.Unlock()
			return err
		}
		if wasStarted {
			if err := l.startScanner(); err != nil {
				l.config = previous
				l.scanner.config = &l.config
				var restartErr error
				if localAdapterEnabled(previous) {
					restartErr = l.startScanner()
				}
				l.lastErr = err.Error()
				l.scannerMu.Unlock()
				if restartErr != nil {
					return errors.Join(err, fmt.Errorf("restore previous BLE scanner settings: %w", restartErr))
				}
				return err
			}
		}
		l.lastErr = ""
	} else {
		l.lastErr = ""
	}
	l.since.Store(time.Now().Unix())
	l.scannerMu.Unlock()
	l.notifyStateChange()
	return nil
}

// OnStateChange notifies the status publisher when scan settings change.
func (l *LocalSource) OnStateChange(fn func()) {
	l.mu.Lock()
	l.onChange = fn
	l.mu.Unlock()
}

func (l *LocalSource) notifyStateChange() {
	l.mu.RLock()
	fn := l.onChange
	l.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

// Status — состояние адаптера для status/ble.
func (l *LocalSource) Status() types.SourceStatus {
	l.scannerMu.RLock()
	defer l.scannerMu.RUnlock()
	adapter := l.config.Adapter
	if adapter == "" {
		adapter = "hci0"
	}
	enabled := localAdapterEnabled(l.config)
	st := types.SourceStatus{
		ID:           LocalSourceID,
		Type:         types.SourceTypeLocal,
		Name:         adapter,
		BLEEnabled:   &enabled,
		ScanInterval: l.config.ScanInterval,
		RestartPause: l.config.RestartPause,
		LastError:    l.lastErr,
		Since:        l.since.Load(),
	}
	if l.config.Name != "" {
		st.Name = l.config.Name
	}
	if l.scanner != nil {
		st.Online = l.scanner.IsRunning() && enabled
		if err := l.scanner.LastError(); err != "" {
			st.LastError = err
		}
	}
	return st
}

// push queues an advertisement; late callbacks after Stop are discarded.
func (l *LocalSource) push(ctx context.Context, adv types.Advertisement) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.closed {
		return
	}
	adv.SourceID = LocalSourceID
	select {
	case l.ch <- adv:
	case <-l.stop:
	case <-ctx.Done():
	}
}

// Stop stops scanning and closes the advertisement channel.
func (l *LocalSource) Stop() {
	l.stopped.Do(func() {
		close(l.stop)
		l.mu.Lock()
		l.closed = true
		l.mu.Unlock()

		l.scannerMu.Lock()
		if l.scanner != nil {
			l.scanner.Stop()
		}
		l.scannerMu.Unlock()

		l.mu.Lock()
		close(l.ch)
		l.mu.Unlock()
	})
}
