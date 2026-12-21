package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/avaksru/ble2homed/internal/adv2eth"
	"github.com/avaksru/ble2homed/internal/ble"
	"github.com/avaksru/ble2homed/internal/config"
	"github.com/avaksru/ble2homed/internal/discovery"
	"github.com/avaksru/ble2homed/internal/esphome"
	"github.com/avaksru/ble2homed/internal/history"
	"github.com/avaksru/ble2homed/internal/mqtt"
	"github.com/avaksru/ble2homed/internal/parser"
	"github.com/avaksru/ble2homed/internal/proxydiscovery"
	"github.com/avaksru/ble2homed/internal/source"
	"github.com/avaksru/ble2homed/internal/web"
	"github.com/avaksru/ble2homed/pkg/types"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	lumberjack "gopkg.in/natefinch/lumberjack.v2"
)

var (
	version       = "2.0.0"
	buildTime     = "unknown"
	logFileWriter *lumberjack.Logger
)

func main() {
	// Флаги командной строки
	configPath := flag.String("config", "", "Path to config file (yaml or json)")
	showVersion := flag.Bool("version", false, "Show version")
	flag.Parse()

	if *showVersion {
		fmt.Printf("ble2homed version %s (built: %s)\n", version, buildTime)
		os.Exit(0)
	}

	// Загрузка конфигурации
	cfg, err := config.LoadConfig(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load config: %v\n", err)
		os.Exit(1)
	}

	// Настройка логирования
	if err := setupLogger(cfg.Log); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to configure logging: %v\n", err)
		os.Exit(1)
	}
	defer func() {
		if err := closeLogFile(); err != nil {
			fmt.Fprintf(os.Stderr, "Failed to close log file: %v\n", err)
		}
	}()

	log.Info().
		Str("version", version).
		Str("base_prefix", cfg.Publish.BasePrefix).
		Msg("Starting ble2homed")

	// Контекст для graceful shutdown по сигналам ОС
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := run(ctx, cfg); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			log.Info().Err(err).Msg("Shutdown complete")
			return
		}
		log.Fatal().Err(err).Msg("Failed to run application")
	}

	log.Info().Msg("Shutdown complete")
}

// setupLogger — настройка zerolog
func setupLogger(logConfig types.LogConfig) error {
	if err := closeLogFile(); err != nil {
		return fmt.Errorf("close previous log file: %w", err)
	}

	filePath := logFilePath(logConfig)
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		return fmt.Errorf("create log directory: %w", err)
	}
	file, err := os.OpenFile(filePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open log file %q: %w", filePath, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close log file %q: %w", filePath, err)
	}

	zerolog.TimeFieldFormat = time.RFC3339

	switch logConfig.Level {
	case "debug":
		zerolog.SetGlobalLevel(zerolog.DebugLevel)
	case "info":
		zerolog.SetGlobalLevel(zerolog.InfoLevel)
	case "warn":
		zerolog.SetGlobalLevel(zerolog.WarnLevel)
	case "error":
		zerolog.SetGlobalLevel(zerolog.ErrorLevel)
	default:
		zerolog.SetGlobalLevel(zerolog.InfoLevel)
	}

	var writers []io.Writer

	// Красивый вывод в консоль
	writers = append(writers, zerolog.ConsoleWriter{Out: os.Stderr})

	logFileWriter = &lumberjack.Logger{
		Filename:   filePath,
		MaxSize:    logConfig.MaxSize,    // MB
		MaxBackups: logConfig.MaxBackups, // количество бэкапов
		MaxAge:     logConfig.MaxAge,     // дней
		Compress:   logConfig.Compress,   // сжимать
	}
	writers = append(writers, logFileWriter)

	// Множественный вывод
	multi := zerolog.MultiLevelWriter(writers...)
	log.Logger = log.Output(multi)
	return nil
}

func closeLogFile() error {
	if logFileWriter == nil {
		return nil
	}
	err := logFileWriter.Close()
	logFileWriter = nil
	return err
}

func logFilePath(logConfig types.LogConfig) string {
	if logConfig.FilePath == "" {
		return types.DefaultLogFilePath
	}
	return filepath.FromSlash(logConfig.FilePath)
}

// run — основная логика приложения
func run(ctx context.Context, cfg *types.Config) error {
	var wg sync.WaitGroup

	// 1. Создаем MQTT клиент
	mqttConfig := &mqtt.MQTTConfig{
		Broker:   cfg.MQTT.Broker,
		Username: cfg.MQTT.Username,
		Password: cfg.MQTT.Password,
		ClientID: cfg.MQTT.ClientID,
		QoS:      cfg.MQTT.QoS,
		Prefix:   cfg.MQTTPrefix,
	}

	mqttClient := mqtt.NewClient(mqttConfig, log.Logger)

	// Всегда работаем в режиме only_known_devices
	cfg.OnlyKnownDevices = true

	// 2. Создаем publisher
	publisher := mqtt.NewPublisher(mqttClient, cfg, log.Logger, version)

	// 3. Загружаем список известных устройств из файла базы данных
	if err := publisher.RefreshKnownDevicesFromDatabase(); err != nil {
		return fmt.Errorf("failed to load known devices from database: %w", err)
	}
	if err := publisher.RefreshSourcesFromDatabase(); err != nil {
		return fmt.Errorf("failed to load sources from database: %w", err)
	}

	// 4. Создаем discovery (Home Assistant MQTT Discovery)
	hadiscovery := discovery.NewDiscovery(mqttClient, log.Logger, cfg.HomeAssistant, cfg.Publish.BasePrefix, cfg.KnownDevices)

	// 4. Создаем history manager
	historyConfig := history.HistoryConfig{
		Enabled:   cfg.History.Enabled,
		Intervals: cfg.History.Intervals,
	}
	historyManager := history.NewManager(historyConfig, log.Logger)

	// 5. Создаем subscriber для команд
	subscriber := mqtt.NewSubscriber(mqttClient, publisher, cfg.Publish.BasePrefix, log.Logger)

	// Обработчик команд BLE
	var bleConfigMu sync.RWMutex
	commandHandler := &BLECommandHandler{
		publisher: publisher,
		logger:    log.Logger,
		config:    cfg,
		configMu:  &bleConfigMu,
	}

	mqttClient.SetConnectHandler(func() {
		if err := subscriber.SubscribeCommands(commandHandler); err != nil {
			log.Error().Err(err).Msg("Failed to subscribe to command topics on MQTT reconnect")
		}
	})

	// Подключаемся к MQTT с повторными попятками
	if err := connectWithRetry(ctx, mqttClient, 20*time.Second); err != nil {
		return fmt.Errorf("failed to connect to MQTT after retries: %w", err)
	}
	defer mqttClient.Disconnect()

	// Публикуем expose на старте для всех известных устройств из базы данных
	for mac := range cfg.KnownDevices {
		if err := publisher.PublishStartupExpose(mac); err != nil {
			log.Warn().Err(err).Str("mac", mac).Msg("Failed to publish startup expose")
		} else {
			log.Debug().Str("mac", mac).Msg("Startup expose published from database")
		}
	}

	// 6. Create the advertisement sources: the local BLE adapter (unless
	// disabled) and the configured ESPHome Bluetooth proxies.
	sources, err := makeSources(cfg, newLocalSource)
	if err != nil {
		return err
	}
	for _, src := range sources {
		if local, ok := src.(*ble.LocalSource); ok {
			commandHandler.local = local
			break
		}
	}
	monitor := source.NewMonitor(sources)
	sourcesMu := sync.RWMutex{}
	sourcesByID := make(map[string]source.Source, len(sources))
	for _, src := range sources {
		sourcesByID[src.ID()] = src
	}
	merger := source.NewMerger(source.MergerConfig{})
	publisher.SetSourceStatus(monitor.Snapshot)
	publisher.SetDeviceLinks(merger.Links)

	// Обработчик advertising данных
	handleAdv := func(adv types.Advertisement) {
		bleConfigMu.RLock()
		bleConfig := cfg.BLE
		bleConfigMu.RUnlock()

		// Автообнаружение брелков iTAG (только при включенном permitJoin)
		isITAG := parser.IsITAGAdvertisement(adv, bleConfig.ITAGNames)

		var parsed map[string]types.ParsedValue
		if isITAG {
			// Для iTAG не нужен парсинг сенсоров — публикуем только rssi и lastSeen
			parsed = make(map[string]types.ParsedValue)
		} else {
			// Парсим данные с поддержкой bindkey для Xiaomi устройств
			parsed = parser.ParseBLEDataWithBindKey(adv, &bleConfig, func(mac string) string {
				normalizedMAC := types.NormalizeMACForTopic(mac)
				if device, exists := cfg.KnownDevices[normalizedMAC]; exists {
					return device.BindKey
				}
				return ""
			})
		}

		log.Debug().
			Str("mac", adv.Addr).
			Str("name", adv.Name).
			Int("rssi", adv.RSSI).
			Bool("itag", isITAG).
			Int("parsed_count", len(parsed)).
			Msg("BLE advertisement processed")

		// Публикуем через publisher
		wasNew := publisher.IsDeviceNew(adv.Addr)
		if err := publisher.PublishAdvertisement(adv.Addr, adv, parsed, isITAG); err != nil {
			log.Error().Err(err).Str("mac", adv.Addr).Msg("Failed to publish advertisement")
			return
		}

		// Если это новое устройство, сразу публикуем обновленный BLE статус
		if wasNew {
			publisher.PublishBleStatusIfChanged()
		}

		// Добавляем в историю
		for key, val := range parsed {
			if val.Value != nil {
				if f, ok := toFloat64(val.Value); ok {
					historyManager.AddValue(adv.Addr, key, f)
				}
			}
		}

		// Публикация Home Assistant discovery при обнаружении устройства
		device, exists := publisher.GetDevice(adv.Addr)
		if exists {
			hadiscovery.PublishDiscovery(device)
		}
	}

	// Запускаем BLE сканер и обработку реклам
	// The handler was written for a single scanner; sources run in parallel,
	// so their advertisements are processed one at a time.
	var handleMu sync.Mutex
	// Copies of one advertisement received by several sources are processed
	// once, attributed to the source that hears the device best.
	handle := func(adv types.Advertisement) {
		handleMu.Lock()
		defer handleMu.Unlock()
		// Фильтр: если permitJoin = false, парсим только из базы известных устройств
		if !publisher.ShouldProcessAdvertisement(adv.Addr) {
			log.Debug().
				Str("mac", adv.Addr).
				Msg("Skipping unknown device (permitJoin=false)")
			return
		}
		if !merger.Accept(&adv) {
			return
		}
		handleAdv(adv)
	}

	// A proxy that connects or disconnects updates status/ble at once.
	sourceStateChanged := func() {
		if monitor.Changed() {
			publisher.PublishBleStatusIfChanged()
		}
	}
	for _, src := range sources {
		if n, ok := src.(source.StateNotifier); ok {
			n.OnStateChange(sourceStateChanged)
		}
	}

	// Start every source; each feeds its own processing loop. Proxies are
	// unavailable at times, so only a failure to start is fatal here.
	for i, src := range sources {
		if err := src.Start(ctx); err != nil {
			stopSources(sources)
			return fmt.Errorf("failed to start advertisement source %s: %w", src.ID(), err)
		}
		go source.Run(ctx, src, log.Logger, func(adv types.Advertisement) {
			monitor.Observe(i)
			handle(adv)
		})
	}
	defer func() {
		sourcesMu.RLock()
		activeSources := make([]source.Source, 0, len(sourcesByID))
		for _, src := range sourcesByID {
			activeSources = append(activeSources, src)
		}
		sourcesMu.RUnlock()
		for _, src := range activeSources {
			src.Stop()
		}
	}()

	// Proxies found over mDNS are added and removed while running.
	var manager *proxydiscovery.Manager
	if cfg.Discovery.MDNS {
		manager = newDiscoveryManager(cfg, sources, publisher, func(p proxydiscovery.Proxy) {
			if err := publisher.AddESPHomeSource(p.SourceConfig()); err != nil {
				log.Error().Err(err).Str("source", p.ID()).Msg("Failed to persist discovered ESPHome source")
			}
			sourcesMu.Lock()
			sourcesByID[p.ID()] = p
			sourcesMu.Unlock()
			if n, ok := p.(source.StateNotifier); ok {
				n.OnStateChange(sourceStateChanged)
			}
			observe := monitor.Add(p)
			if err := p.Start(ctx); err != nil {
				log.Error().Err(err).Str("source", p.ID()).Msg("Failed to start discovered source")
			}
			go source.Run(ctx, p, log.Logger, func(adv types.Advertisement) {
				observe()
				handle(adv)
			})
			sourceStateChanged()
		}, func(p proxydiscovery.Proxy) {
			sourcesMu.Lock()
			delete(sourcesByID, p.ID())
			sourcesMu.Unlock()
			monitor.Remove(p)
			p.Stop()
			sourceStateChanged()
		})
		wg.Add(1)
		go func() {
			defer wg.Done()
			manager.Run(ctx)
		}()
	}
	commandHandler.removeSource = func(id string) error {
		sourcesMu.RLock()
		src := sourcesByID[id]
		sourcesMu.RUnlock()
		if src == nil {
			return fmt.Errorf("source not found: %s", id)
		}
		var status *types.SourceStatus
		for _, current := range monitor.Snapshot() {
			if current.ID == id {
				copy := current
				status = &copy
				break
			}
		}
		if status == nil {
			return fmt.Errorf("source status not found: %s", id)
		}
		if status.Type == types.SourceTypeLocal {
			return errors.New("the local BLE adapter cannot be removed")
		}
		if err := publisher.RemoveSource(*status); err != nil {
			return fmt.Errorf("persist source removal: %w", err)
		}
		if manager != nil && manager.RemoveSource(id) {
			return nil
		}
		if manager != nil {
			manager.RemoveStatic(id)
		}
		sourcesMu.Lock()
		delete(sourcesByID, id)
		sourcesMu.Unlock()
		monitor.Remove(src)
		src.Stop()
		sourceStateChanged()
		return nil
	}
	commandHandler.addSource = func(esphomeConfig types.ESPHomeSourceConfig, adv2ethConfig types.Adv2EthSourceConfig) error {
		var src source.Source
		var persist func() error
		switch {
		case esphomeConfig.Host != "":
			proxy, err := esphome.New(&esphomeConfig, log.Logger,
				esphome.WithClientInfo("ble2homed "+version))
			if err != nil {
				return err
			}
			src = proxy
			persist = func() error { return publisher.AddESPHomeSource(proxy.SourceConfig()) }
		case adv2ethConfig.Host != "":
			proxy, err := adv2eth.New(&adv2ethConfig, log.Logger)
			if err != nil {
				return err
			}
			src = proxy
			persist = func() error { return publisher.AddAdv2EthSource(adv2ethConfig) }
		default:
			return errors.New("source host is required")
		}

		status := sourceStatus(src)
		sourcesMu.Lock()
		if _, exists := sourcesByID[src.ID()]; exists {
			sourcesMu.Unlock()
			src.Stop()
			return fmt.Errorf("source already exists: %s", src.ID())
		}
		for _, current := range sourcesByID {
			currentStatus := sourceStatus(current)
			if currentStatus.Type == status.Type && currentStatus.Host != "" && strings.EqualFold(currentStatus.Host, status.Host) {
				sourcesMu.Unlock()
				src.Stop()
				return fmt.Errorf("source endpoint already exists: %s", status.Host)
			}
		}
		sourcesByID[src.ID()] = src
		sourcesMu.Unlock()

		if manager != nil {
			if static, ok := src.(proxydiscovery.Static); ok {
				manager.AddStatic(static)
			}
		}
		if notifier, ok := src.(source.StateNotifier); ok {
			notifier.OnStateChange(sourceStateChanged)
		}
		observe := monitor.Add(src)
		if err := src.Start(ctx); err != nil {
			monitor.Remove(src)
			if manager != nil {
				manager.RemoveStatic(src.ID())
			}
			sourcesMu.Lock()
			delete(sourcesByID, src.ID())
			sourcesMu.Unlock()
			src.Stop()
			return fmt.Errorf("start source %s: %w", src.ID(), err)
		}
		if err := persist(); err != nil {
			monitor.Remove(src)
			if manager != nil {
				manager.RemoveStatic(src.ID())
			}
			sourcesMu.Lock()
			delete(sourcesByID, src.ID())
			sourcesMu.Unlock()
			src.Stop()
			return fmt.Errorf("save source %s: %w", src.ID(), err)
		}
		go source.Run(ctx, src, log.Logger, func(adv types.Advertisement) {
			observe()
			handle(adv)
		})
		sourceStateChanged()
		return nil
	}
	commandHandler.updateSource = func(id string, esphomeConfig types.ESPHomeSourceConfig, adv2ethConfig types.Adv2EthSourceConfig) error {
		sourcesMu.RLock()
		current := sourcesByID[id]
		sourcesMu.RUnlock()
		if current == nil {
			return fmt.Errorf("source not found: %s", id)
		}

		var previousESP types.ESPHomeSourceConfig
		var previousAdv types.Adv2EthSourceConfig
		switch proxy := current.(type) {
		case *esphome.ESPHomeSource:
			previousESP = proxy.SourceConfig()
			if esphomeConfig.Host != "" && esphomeConfig.Key == "" {
				esphomeConfig.Key = previousESP.Key
			}
		case *adv2eth.Source:
			previousAdv = proxy.SourceConfig()
		default:
			return fmt.Errorf("source %q cannot be edited", id)
		}

		if err := commandHandler.removeSource(id); err != nil {
			return fmt.Errorf("remove existing source: %w", err)
		}
		if err := commandHandler.addSource(esphomeConfig, adv2ethConfig); err != nil {
			if restoreErr := commandHandler.addSource(previousESP, previousAdv); restoreErr != nil {
				return errors.Join(fmt.Errorf("update source: %w", err),
					fmt.Errorf("restore previous source: %w", restoreErr))
			}
			return fmt.Errorf("update source: %w", err)
		}
		return nil
	}

	// 7. Запускаем веб-сервер
	webServer := web.NewServer(&cfg.Web, publisher, log.Logger)
	if err := webServer.Start(); err != nil {
		log.Warn().Err(err).Msg("Failed to start web server")
	}
	defer webServer.Stop()

	// 8. Публикуем availability Home Assistant
	hadiscovery.PublishAvailability()

	// 9. Периодические задачи
	wg.Add(1)
	go func() {
		defer wg.Done()
		periodicTasks(ctx, publisher, hadiscovery, historyManager, monitor)
	}()

	log.Info().Msg("ble2homed is running")
	wg.Wait()
	return nil
}

func sourceStatus(src source.Source) types.SourceStatus {
	if reporter, ok := src.(source.StatusReporter); ok {
		return reporter.Status()
	}
	return types.SourceStatus{ID: src.ID()}
}

// newLocalSource opens the local adapter; tests replace it.
func newLocalSource(cfg *types.BLEConfig) (source.Source, error) {
	return ble.NewLocalSource(cfg, log.Logger)
}

// makeSources builds the advertisement sources from the configuration. The
// local adapter is created unless "ble": {"enabled": false} is set; when it
// is not available, a warning is logged and the daemon continues with any
// configured network sources (or waits for a source to be added from the UI).
// When present, a disabled local source remains visible so it can be re-enabled
// from the web UI.
func makeSources(cfg *types.Config, newLocal func(*types.BLEConfig) (source.Source, error)) ([]source.Source, error) {
	var sources []source.Source
	if cfg.LocalAdapterEnabled() {
		local, err := newLocal(&cfg.BLE)
		if err != nil {
			log.Warn().Err(err).Msg("Local BLE adapter is not available; continuing without local scanning")
		} else {
			sources = append(sources, local)
		}
	} else {
		local, err := newLocal(&cfg.BLE)
		if err != nil {
			log.Warn().Err(err).Msg("Local BLE adapter is not available; local scanning controls are unavailable")
		} else {
			sources = append(sources, local)
		}
	}
	for i := range cfg.Sources {
		proxy, err := esphome.New(&cfg.Sources[i], log.Logger,
			esphome.WithClientInfo("ble2homed "+version))
		if err != nil {
			return nil, fmt.Errorf("failed to create ESPHome source: %w", err)
		}
		sources = append(sources, proxy)
	}
	for i := range cfg.Adv2Eth {
		tcpSource, err := adv2eth.New(&cfg.Adv2Eth[i], log.Logger)
		if err != nil {
			return nil, fmt.Errorf("failed to create WCHBLE2ETH source: %w", err)
		}
		sources = append(sources, tcpSource)
	}
	return sources, nil
}

// newDiscoveryManager creates the mDNS discovery of ESPHome proxies; the
// configured proxies among sources are not added twice.
func newDiscoveryManager(cfg *types.Config, sources []source.Source, publisher *mqtt.Publisher, add, remove func(proxydiscovery.Proxy)) *proxydiscovery.Manager {
	var static []proxydiscovery.Static
	for _, src := range sources {
		if s, ok := src.(proxydiscovery.Static); ok {
			static = append(static, s)
		}
	}
	logger := log.Logger.With().Str("component", "mdns").Logger()
	log.Info().Strs("interfaces", cfg.Discovery.Interfaces).Int("interval", cfg.Discovery.Interval).
		Msg("mDNS discovery is configured; queries run only while Permit Join is enabled")
	return proxydiscovery.New(proxydiscovery.Options{
		Config:  cfg.Discovery,
		Browser: &proxydiscovery.MDNSBrowser{Interfaces: cfg.Discovery.Interfaces, Logger: logger},
		Factory: func(c types.ESPHomeSourceConfig, failure error) (proxydiscovery.Proxy, error) {
			opts := []esphome.Option{esphome.WithClientInfo("ble2homed " + version), esphome.WithDiscovered()}
			if failure != nil {
				opts = append(opts, esphome.WithFailure(failure))
			}
			return esphome.New(&c, log.Logger, opts...)
		},
		Static:  static,
		Enabled: publisher.IsPermitJoin,
		Skip: func(node proxydiscovery.Node) bool {
			return publisher.IsSourceRemoved(types.SourceTypeESPHome, node.Addr, node.Port, node.Name)
		},
		Add:    add,
		Remove: remove,
		Logger: logger,
	})
}

// stopSources stops the sources that were created.
func stopSources(sources []source.Source) {
	for _, src := range sources {
		src.Stop()
	}
}

// periodicTasks — периодические задачи
func periodicTasks(ctx context.Context, publisher *mqtt.Publisher, hadiscovery *discovery.Discovery, historyManager *history.Manager, monitor *source.Monitor) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	historyTicker := time.NewTicker(10 * time.Second)
	defer historyTicker.Stop()

	bleStatusTicker := time.NewTicker(60 * time.Second)
	defer bleStatusTicker.Stop()

	cleanupTicker := time.NewTicker(1 * time.Hour)
	defer cleanupTicker.Stop()

	// The local adapter does not report its state changes; poll it.
	sourceTicker := time.NewTicker(15 * time.Second)
	defer sourceTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Публикация Home Assistant discovery для всех устройств
			for _, device := range publisher.GetAllDevices() {
				hadiscovery.PublishDiscovery(device)
			}
			// Публикация availability Home Assistant
			hadiscovery.PublishAvailability()
			// Проверка устройств на offline по presence_timeout
			publisher.CheckOfflineDevices()

		case <-bleStatusTicker.C:
			// Republished every minute so that the advertisement rates of
			// the sources stay current.
			publisher.PublishBleStatusNow()

		case <-sourceTicker.C:
			if monitor.Changed() {
				publisher.PublishBleStatusIfChanged()
			}

		case <-historyTicker.C:
			// Публикация исторических данных
			for mac, device := range publisher.GetAllDevices() {
				averages := historyManager.GetAllAverages(mac)
				for field, intervals := range averages {
					for interval, avg := range intervals {
						publisher.PublishHistoryValue(mac, field, interval, avg)
					}
				}
				_ = device
			}

		case <-cleanupTicker.C:
			// Очистка старых данных (7 дней)
			historyManager.Cleanup(7 * 24 * time.Hour)
		}
	}
}

// BLECommandHandler — обработчик команд BLE
type BLECommandHandler struct {
	publisher    *mqtt.Publisher
	logger       zerolog.Logger
	config       *types.Config
	configMu     *sync.RWMutex
	local        *ble.LocalSource
	addSource    func(types.ESPHomeSourceConfig, types.Adv2EthSourceConfig) error
	updateSource func(string, types.ESPHomeSourceConfig, types.Adv2EthSourceConfig) error
	removeSource func(string) error
}

func parseSourceConfig(data map[string]interface{}) (types.ESPHomeSourceConfig, types.Adv2EthSourceConfig, error) {
	var request struct {
		Type        string `json:"type"`
		Host        string `json:"host"`
		Port        int    `json:"port"`
		Name        string `json:"name"`
		Keepalive   int    `json:"keepalive"`
		PassiveScan bool   `json:"passive_scan"`
		Key         string `json:"key"`
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return types.ESPHomeSourceConfig{}, types.Adv2EthSourceConfig{}, fmt.Errorf("encode source configuration: %w", err)
	}
	if err := json.Unmarshal(payload, &request); err != nil {
		return types.ESPHomeSourceConfig{}, types.Adv2EthSourceConfig{}, fmt.Errorf("invalid source configuration: %w", err)
	}

	switch request.Type {
	case types.SourceTypeESPHome:
		cfg := types.ESPHomeSourceConfig{
			Host: request.Host, Port: request.Port, Name: request.Name,
			Keepalive: request.Keepalive, PassiveScan: request.PassiveScan, Key: request.Key,
		}
		if err := cfg.Normalize(); err != nil {
			return types.ESPHomeSourceConfig{}, types.Adv2EthSourceConfig{}, err
		}
		return cfg, types.Adv2EthSourceConfig{}, nil
	case types.SourceTypeAdv2Eth:
		cfg := types.Adv2EthSourceConfig{Host: request.Host, Port: request.Port, Name: request.Name}
		if err := cfg.Normalize(); err != nil {
			return types.ESPHomeSourceConfig{}, types.Adv2EthSourceConfig{}, err
		}
		return types.ESPHomeSourceConfig{}, cfg, nil
	default:
		return types.ESPHomeSourceConfig{}, types.Adv2EthSourceConfig{}, fmt.Errorf("unsupported Bluetooth proxy type %q", request.Type)
	}
}

func (h *BLECommandHandler) AddSource(data map[string]interface{}) error {
	if h.addSource == nil {
		return errors.New("source management is unavailable")
	}
	esphomeConfig, adv2ethConfig, err := parseSourceConfig(data)
	if err != nil {
		return err
	}
	return h.addSource(esphomeConfig, adv2ethConfig)
}

func (h *BLECommandHandler) UpdateSource(id string, data map[string]interface{}) error {
	if h.updateSource == nil {
		return errors.New("source management is unavailable")
	}
	if id == "" {
		return errors.New("source identifier is required")
	}
	esphomeConfig, adv2ethConfig, err := parseSourceConfig(data)
	if err != nil {
		return err
	}
	return h.updateSource(id, esphomeConfig, adv2ethConfig)
}

func (h *BLECommandHandler) HandleBLEConfig(data map[string]interface{}) error {
	var update struct {
		Name         *string `json:"name"`
		Enabled      *bool   `json:"enabled"`
		ScanInterval *int    `json:"scan_interval"`
		RestartPause *int    `json:"restart_pause"`
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode BLE configuration update: %w", err)
	}
	if err := json.Unmarshal(payload, &update); err != nil {
		return fmt.Errorf("invalid BLE configuration update: %w", err)
	}
	if update.Name == nil && update.Enabled == nil && update.ScanInterval == nil && update.RestartPause == nil {
		return errors.New("BLE configuration update has no supported fields")
	}
	if h.local == nil || h.config == nil {
		return errors.New("local BLE source is unavailable")
	}
	if h.configMu != nil {
		h.configMu.Lock()
		defer h.configMu.Unlock()
	}

	previous := h.config.BLE
	next := previous
	if update.Enabled != nil {
		enabled := *update.Enabled
		next.Enabled = &enabled
	}
	if update.Name != nil {
		next.Name = strings.TrimSpace(*update.Name)
	}
	if update.ScanInterval != nil {
		next.ScanInterval = *update.ScanInterval
	}
	if update.RestartPause != nil {
		next.RestartPause = *update.RestartPause
	}
	if next.ScanInterval < 0 || next.RestartPause < 0 {
		return errors.New("scan interval and restart pause must be zero or greater")
	}
	if err := h.local.UpdateConfig(next); err != nil {
		return fmt.Errorf("apply local BLE settings: %w", err)
	}

	h.config.BLE = next
	h.publisher.PublishBleStatusNow()
	return nil
}

func (h *BLECommandHandler) RemoveSource(id string) error {
	if h.removeSource == nil {
		return errors.New("source management is unavailable")
	}
	return h.removeSource(id)
}

func (h *BLECommandHandler) HandleWrite(mac, service, char string, payload []byte) error {
	h.logger.Info().
		Str("mac", mac).
		Str("service", service).
		Str("char", char).
		Int("payload_len", len(payload)).
		Msg("BLE write command")

	// TODO: Реализовать BLE write через подключение к устройству
	return fmt.Errorf("BLE write not implemented yet")
}

func (h *BLECommandHandler) HandleRead(mac, service, char string) ([]byte, error) {
	h.logger.Info().
		Str("mac", mac).
		Str("service", service).
		Str("char", char).
		Msg("BLE read command")

	// TODO: Реализовать BLE read через подключение к устройству
	return nil, fmt.Errorf("BLE read not implemented yet")
}

func (h *BLECommandHandler) HandleNotify(mac, service, char string, enable bool) error {
	h.logger.Info().
		Str("mac", mac).
		Str("service", service).
		Str("char", char).
		Bool("enable", enable).
		Msg("BLE notify command")

	// TODO: Реализовать BLE notify через подключение к устройству
	return fmt.Errorf("BLE notify not implemented yet")
}

func (h *BLECommandHandler) HandlePing(mac string) error {
	h.logger.Info().Str("mac", mac).Msg("Ping command")
	return nil
}

// toFloat64 — преобразование interface{} в float64
func toFloat64(v interface{}) (float64, bool) {
	switch val := v.(type) {
	case float64:
		return val, true
	case float32:
		return float64(val), true
	case int:
		return float64(val), true
	case int64:
		return float64(val), true
	case int32:
		return float64(val), true
	default:
		return 0, false
	}
}

// connectWithRetry — подключение к MQTT с повторными попытками
func connectWithRetry(ctx context.Context, client *mqtt.Client, retryInterval time.Duration) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			if err := client.Connect(); err == nil {
				log.Info().Msg("Successfully connected to MQTT broker")
				return nil
			}

			log.Warn().Dur("retry_interval", retryInterval).Msg("Failed to connect to MQTT, retrying in 20 seconds")
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(retryInterval):
				continue
			}
		}
	}
}
