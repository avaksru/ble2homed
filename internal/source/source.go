// Package source описывает источник BLE-реклам и общий цикл их обработки.
//
// Источник (локальный адаптер через BlueZ, в будущем ESPHome Bluetooth
// proxy) только принимает рекламу и отдаёт её в канал; разбор и публикация
// одинаковы для всех источников и живут в Run.
package source

import (
	"context"
	"runtime/debug"

	"github.com/avaksru/ble2homed/internal/advdata"
	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

// Source — источник BLE-реклам.
type Source interface {
	// ID — идентификатор источника, попадает в Advertisement.SourceID.
	ID() string
	// Start запускает приём; реклама приходит в Advertisements() до Stop
	// или отмены ctx.
	Start(ctx context.Context) error
	// Stop останавливает приём и закрывает канал Advertisements().
	Stop()
	// Advertisements — канал принятых реклам; один на всё время жизни источника.
	Advertisements() <-chan types.Advertisement
}

// Run читает рекламу из src и передаёт её в handler, пока не отменён ctx или
// не закрыт канал источника. Если источник прислал сырой AD (Raw), поля
// Name/Manufacturer/ServiceData сначала восстанавливаются из него.
//
// Паника в handler перехватывается: реклама приходит от недоверенных
// устройств, и ошибка разбора одного пакета не должна ронять демон.
func Run(ctx context.Context, src Source, logger zerolog.Logger, handler func(types.Advertisement)) {
	ch := src.Advertisements()
	for {
		select {
		case <-ctx.Done():
			return
		case adv, ok := <-ch:
			if !ok {
				return
			}
			if err := advdata.Fill(&adv); err != nil {
				logger.Debug().Err(err).
					Str("mac", adv.Addr).
					Str("source", adv.SourceID).
					Msg("Malformed raw advertising data, using parsed part")
			}
			handle(logger, handler, adv)
		}
	}
}

func handle(logger zerolog.Logger, handler func(types.Advertisement), adv types.Advertisement) {
	defer func() {
		if r := recover(); r != nil {
			logger.Error().
				Interface("panic", r).
				Str("mac", adv.Addr).
				Bytes("stack", debug.Stack()).
				Msg("Recovered from panic in advertisement handler")
		}
	}()
	handler(adv)
}
