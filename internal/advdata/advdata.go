// Package advdata разбирает сырые BLE AD-структуры (Advertising Data,
// Core Spec Vol 3 Part C §11) в поля types.Advertisement.
//
// Нужен для источников, которые отдают рекламу целиком (ESPHome Bluetooth
// proxy присылает до 62 байт advertising + scan response). Поля заполняются
// в том же виде, что получает LocalSource от BlueZ через tinygo, чтобы
// парсеры в internal/parser работали одинаково для любого источника.
package advdata

import (
	"encoding/binary"
	"errors"

	"github.com/avaksru/ble2homed/pkg/types"
)

// Типы AD-структур (Assigned Numbers, "Common Data Types").
const (
	TypeFlags             = 0x01
	TypeUUID16Incomplete  = 0x02
	TypeUUID16Complete    = 0x03
	TypeUUID32Incomplete  = 0x04
	TypeUUID32Complete    = 0x05
	TypeUUID128Incomplete = 0x06
	TypeUUID128Complete   = 0x07
	TypeNameShortened     = 0x08
	TypeNameComplete      = 0x09
	TypeServiceData16     = 0x16
	TypeServiceData32     = 0x20
	TypeServiceData128    = 0x21
	TypeManufacturerData  = 0xFF
)

var (
	// ErrTruncated — длина AD-структуры выходит за конец буфера.
	ErrTruncated = errors.New("advdata: truncated AD structure")
	// ErrMalformed — структура короче обязательного заголовка (UUID, company ID).
	ErrMalformed = errors.New("advdata: malformed AD structure")
)

// Manufacturer — одна структура Manufacturer Specific Data.
type Manufacturer struct {
	CompanyID uint16
	Data      []byte // без company ID
}

// Fields — результат разбора сырого AD.
type Fields struct {
	Flags        byte
	HasFlags     bool
	Name         string // Complete Local Name, иначе Shortened
	Services     []string
	ServiceData  []types.ServiceData // UUID в формате tinygo (128-бит, нижний регистр)
	Manufacturer []Manufacturer
}

// Parse разбирает сырые AD-структуры.
//
// Разбор не останавливается на кривой структуре: всё, что удалось прочитать
// до ошибки, возвращается вместе с ErrTruncated/ErrMalformed. Структура
// нулевой длины означает конец значимых данных (дальше padding) и ошибкой
// не считается. Срезы в результате ссылаются на raw — не изменяйте raw,
// пока результат используется.
//
// Повторы: для имени побеждает первое Complete, иначе первое Shortened;
// service data с одинаковым UUID схлопывается, остаётся последнее значение
// (как в словаре ServiceData у BlueZ); manufacturer data и списки UUID
// сохраняются все в порядке появления.
func Parse(raw []byte) (Fields, error) {
	var f Fields
	var err error
	var shortName string
	haveComplete := false

	for i := 0; i < len(raw); {
		l := int(raw[i])
		if l == 0 {
			break
		}
		if i+1+l > len(raw) {
			return finish(f, haveComplete, shortName), ErrTruncated
		}
		typ, data := raw[i+1], raw[i+2:i+1+l]
		i += 1 + l

		switch typ {
		case TypeFlags:
			if len(data) > 0 {
				f.Flags, f.HasFlags = data[0], true
			}
		case TypeUUID16Incomplete, TypeUUID16Complete:
			err = firstErr(err, appendUUIDs(&f.Services, data, 2))
		case TypeUUID32Incomplete, TypeUUID32Complete:
			err = firstErr(err, appendUUIDs(&f.Services, data, 4))
		case TypeUUID128Incomplete, TypeUUID128Complete:
			err = firstErr(err, appendUUIDs(&f.Services, data, 16))
		case TypeNameComplete:
			if !haveComplete {
				f.Name, haveComplete = string(data), true
			}
		case TypeNameShortened:
			if shortName == "" {
				shortName = string(data)
			}
		case TypeServiceData16, TypeServiceData32, TypeServiceData128:
			n := 2
			if typ == TypeServiceData32 {
				n = 4
			} else if typ == TypeServiceData128 {
				n = 16
			}
			if len(data) < n {
				err = firstErr(err, ErrMalformed)
				continue
			}
			f.ServiceData = setServiceData(f.ServiceData, UUIDString(data[:n]), data[n:])
		case TypeManufacturerData:
			if len(data) < 2 {
				err = firstErr(err, ErrMalformed)
				continue
			}
			f.Manufacturer = append(f.Manufacturer, Manufacturer{
				CompanyID: binary.LittleEndian.Uint16(data),
				Data:      data[2:],
			})
		}
	}
	return finish(f, haveComplete, shortName), err
}

func finish(f Fields, haveComplete bool, shortName string) Fields {
	if !haveComplete {
		f.Name = shortName
	}
	return f
}

func firstErr(prev, next error) error {
	if prev != nil {
		return prev
	}
	return next
}

func appendUUIDs(dst *[]string, data []byte, n int) error {
	for len(data) >= n {
		*dst = append(*dst, UUIDString(data[:n]))
		data = data[n:]
	}
	if len(data) != 0 {
		return ErrMalformed
	}
	return nil
}

func setServiceData(list []types.ServiceData, uuid string, data []byte) []types.ServiceData {
	for i := range list {
		if list[i].UUID == uuid {
			list[i].Data = data
			return list
		}
	}
	return append(list, types.ServiceData{UUID: uuid, Data: data})
}

// UUIDString переводит UUID из AD (little-endian, 2, 4 или 16 байт) в строку
// того же вида, что bluetooth.UUID.String() в tinygo: 128-бит, нижний регистр,
// 16/32-битные дополняются Bluetooth Base UUID. Другие длины дают "".
func UUIDString(le []byte) string {
	var u [16]byte // big-endian
	switch len(le) {
	case 2, 4:
		// 0000xxxx-0000-1000-8000-00805f9b34fb
		copy(u[4:], []byte{0x00, 0x00, 0x10, 0x00, 0x80, 0x00, 0x00, 0x80, 0x5f, 0x9b, 0x34, 0xfb})
		for i, b := range le {
			u[3-i] = b
		}
	case 16:
		for i, b := range le {
			u[15-i] = b
		}
	default:
		return ""
	}

	const hexdigits = "0123456789abcdef"
	s := make([]byte, 0, 36)
	for i, b := range u {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			s = append(s, '-')
		}
		s = append(s, hexdigits[b>>4], hexdigits[b&0x0f])
	}
	return string(s)
}

// ManufacturerBytes возвращает первую запись с ненулевым company ID в виде,
// который ждут парсеры: [company_id_lo, company_id_hi, data...]. Записи с
// company ID 0 пропускаются так же, как в LocalSource. Нет подходящей — nil.
func ManufacturerBytes(list []Manufacturer) []byte {
	for _, md := range list {
		if md.CompanyID != 0 {
			data := make([]byte, 2+len(md.Data))
			binary.LittleEndian.PutUint16(data, md.CompanyID)
			copy(data[2:], md.Data)
			return data
		}
	}
	return nil
}

// Fill заполняет Name, Manufacturer и ServiceData из adv.Raw, если источник
// передал сырой AD. Уже заполненные поля не трогает; при adv.Raw == nil
// ничего не делает. Ошибка разбора возвращается, но прочитанные до неё
// поля всё равно применяются.
func Fill(adv *types.Advertisement) error {
	if adv.Raw == nil {
		return nil
	}
	f, err := Parse(adv.Raw)
	if adv.Name == "" {
		adv.Name = f.Name
	}
	if adv.Manufacturer == nil {
		adv.Manufacturer = ManufacturerBytes(f.Manufacturer)
	}
	if adv.ServiceData == nil {
		adv.ServiceData = f.ServiceData
	}
	return err
}
