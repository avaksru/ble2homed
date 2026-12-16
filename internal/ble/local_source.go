package ble

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

// LocalSourceID — SourceID реклам, принятых локальным адаптером.
const LocalSourceID = "local"

// localQueueSize — буфер между колбэком BlueZ и обработчиком. Сканер уже
// отбрасывает повторы чаще раза в секунду на устройство, так что очередь
// нужна только чтобы сгладить всплески.
const localQueueSize = 256

// LocalSource — источник реклам от локального BLE-адаптера (tinygo/BlueZ),
// реализует source.Source. Сырой AD BlueZ не отдаёт, поэтому Raw пуст, а
// поля разобраны tinygo.
type LocalSource struct {
	scanner *Scanner
	ch      chan types.Advertisement
	stop    chan struct{}

	mu      sync.RWMutex // защищает closed от гонки колбэка и Stop
	closed  bool
	stopped sync.Once
	since   atomic.Int64 // время запуска, Unix
}

// NewLocalSource включает адаптер и создаёт источник.
func NewLocalSource(config *types.BLEConfig, logger zerolog.Logger) (*LocalSource, error) {
	scanner, err := NewScanner(config, logger)
	if err != nil {
		return nil, err
	}
	return newLocalSource(scanner), nil
}

func newLocalSource(scanner *Scanner) *LocalSource {
	return &LocalSource{
		scanner: scanner,
		ch:      make(chan types.Advertisement, localQueueSize),
		stop:    make(chan struct{}),
	}
}

// ID — идентификатор источника.
func (l *LocalSource) ID() string { return LocalSourceID }

// Advertisements — канал принятых реклам.
func (l *LocalSource) Advertisements() <-chan types.Advertisement { return l.ch }

// Start запускает сканирование.
func (l *LocalSource) Start(ctx context.Context) error {
	l.scanner.SetAdvertisementHandler(func(adv types.Advertisement) { l.push(ctx, adv) })
	l.since.Store(time.Now().Unix())
	return l.scanner.Start(ctx)
}

// Status — состояние адаптера для status/ble (реализует source.StatusReporter).
func (l *LocalSource) Status() types.SourceStatus {
	st := types.SourceStatus{
		ID:        LocalSourceID,
		Type:      types.SourceTypeLocal,
		Online:    l.scanner.IsRunning(),
		LastError: l.scanner.LastError(),
		Since:     l.since.Load(),
	}
	if l.scanner.config != nil {
		st.Name = l.scanner.config.Adapter
	}
	return st
}

// push кладёт рекламу в канал; ждёт место в буфере, пока источник не
// остановлен. Колбэк сканера может прийти и после Stop — тогда реклама
// отбрасывается.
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

// Stop останавливает сканирование и закрывает канал. Повторный вызов безопасен.
func (l *LocalSource) Stop() {
	l.stopped.Do(func() {
		close(l.stop) // разблокировать push, ждущий место в буфере
		l.scanner.Stop()
		l.mu.Lock()
		l.closed = true
		close(l.ch)
		l.mu.Unlock()
	})
}
