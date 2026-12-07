package discovery

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/avaksru/ble2homed/internal/mqtt"
	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
)

// Discovery — Home Assistant MQTT Discovery
type Discovery struct {
	client       *mqtt.Client
	logger       zerolog.Logger
	cfg          types.HomeAssistantConfig
	basePrefix   string
	knownDevices map[string]types.KnownDevice
}

// NewDiscovery — создание нового Home Assistant discovery
func NewDiscovery(client *mqtt.Client, logger zerolog.Logger, cfg types.HomeAssistantConfig, basePrefix string, knownDevices map[string]types.KnownDevice) *Discovery {
	return &Discovery{
		client:       client,
		logger:       logger.With().Str("component", "discovery").Logger(),
		cfg:          cfg,
		basePrefix:   basePrefix,
		knownDevices: knownDevices,
	}
}

// PublishDiscovery publicaет Home Assistant MQTT discovery-сообщения для устройства.
// Публикуется только если: enabled=true в конфиге И Discovery=true для устройства.
func (d *Discovery) PublishDiscovery(device *types.Device) {
	if !d.cfg.Enabled {
		return
	}

	// Проверяем, включен ли discovery для этого устройства
	knownDevice, exists := d.knownDevices[device.MAC]
	if !exists || !knownDevice.HOMEdDiscovery {
		return
	}

	d.publishDeviceDiscovery(device, knownDevice)
}

func (d *Discovery) publishDeviceDiscovery(device *types.Device, knownDevice types.KnownDevice) {
	topicName := types.NormalizeMACForTopic(device.MAC)
	stateTopic := fmt.Sprintf("%s/fd/ble/%s", d.basePrefix, topicName)
	availabilityTopic := d.cfg.Status
	if availabilityTopic == "" {
		availabilityTopic = fmt.Sprintf("%s/device/ble/%s", d.basePrefix, topicName)
	}

	deviceName := knownDevice.Name
	if deviceName == "" {
		deviceName = topicName
	}

	deviceInfo := map[string]interface{}{
		"identifiers": []string{topicName},
		"name":        deviceName,
		"manufacturer": "ble2homed",
	}
	if knownDevice.Model != "" {
		deviceInfo["model"] = knownDevice.Model
	}

	// Для iTAG брелков публикуем только датчик RSSI
	if device.IsITAG {
		d.publishSensorDiscovery(topicName, "RSSI", "rssi", stateTopic, availabilityTopic, "dBm", "signal_strength", deviceInfo)
		return
	}

	// Публикуем discovery для каждого expose из устройства
	exposeList := device.GetExposeList()
	for _, expose := range exposeList {
		d.publishSensorDiscovery(
			topicName,
			expose.Name,
			expose.Property,
			stateTopic,
			availabilityTopic,
			expose.Unit,
			expose.Type,
			deviceInfo,
		)
	}
}

func (d *Discovery) publishSensorDiscovery(topicName, name, property, stateTopic, availabilityTopic, unit, deviceClass string, deviceInfo map[string]interface{}) {
	// Определяем компонент Home Assistant
	component := "sensor"
	if deviceClass == "binary_sensor" {
		component = "binary_sensor"
	}

	// Unique ID на основе MAC и свойства
	uniqueID := fmt.Sprintf("ble2homed_%s_%s", topicName, property)

	// Object ID для топика (без двоеточий, нижний регистр)
	objectID := strings.ToLower(fmt.Sprintf("%s_%s", topicName, property))
	objectID = strings.ReplaceAll(objectID, ":", "")

	config := map[string]interface{}{
		"name":                      name,
		"unique_id":                 uniqueID,
		"state_topic":               stateTopic,
		"availability_topic":        availabilityTopic,
		"payload_available":         "online",
		"payload_not_available":     "offline",
		"device":                    deviceInfo,
	}

	if component == "sensor" {
		if unit != "" {
			config["unit_of_measurement"] = unit
		}
		if deviceClass != "" {
			config["device_class"] = deviceClass
		}
		// value_template для извлечения значения из плоского JSON
		config["value_template"] = fmt.Sprintf("{{ value_json.%s }}", property)
	} else {
		if deviceClass != "" {
			config["device_class"] = deviceClass
		}
		config["value_template"] = fmt.Sprintf("{{ value_json.%s }}", property)
	}

	// Топик discovery: {prefix}/{component}/{object_id}/config
	topic := fmt.Sprintf("%s/%s/%s/config", d.cfg.Prefix, component, objectID)
	payload, err := json.Marshal(config)
	if err != nil {
		d.logger.Error().Err(err).Str("mac", topicName).Msg("Failed to marshal discovery config")
		return
	}

	if err := d.client.PublishJSON(topic, payload, true); err != nil {
		d.logger.Error().Err(err).Str("mac", topicName).Str("topic", topic).Msg("Failed to publish Home Assistant discovery config")
	} else {
		d.logger.Debug().Str("mac", topicName).Str("topic", topic).Str("name", name).Msg("Home Assistant discovery published")
	}
}

// PublishAvailability — публикация топика доступности Home Assistant
func (d *Discovery) PublishAvailability() {
	if !d.cfg.Enabled {
		return
	}

	payload := []byte(`{"status":"online"}`)
	if err := d.client.PublishJSON(d.cfg.Status, payload, true); err != nil {
		d.logger.Error().Err(err).Str("topic", d.cfg.Status).Msg("Failed to publish Home Assistant availability")
	}
}

// HasDiscoveryDevices — проверяет, есть ли хотя бы одно устройство с включённым Discovery
func (d *Discovery) HasDiscoveryDevices() bool {
	if !d.cfg.Enabled {
		return false
	}
	for mac, knownDevice := range d.knownDevices {
		if knownDevice.HOMEdDiscovery {
			_ = mac
			return true
		}
	}
	return false
}
