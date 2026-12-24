# homed-bt - Bluetooth to MQTT Bridge

Полноценный BLE для интеграции Bluetooth Low Energy устройств в экосистему HOMEd. Сканирует эфир, парсит рекламные пакеты и публикует все данные в MQTT по стандарту HOMEd.

## 🚀 Установка

Все варианты (архив, `.ipk`, `.apk`, `.deb`, `install.sh`) ставят одни и те же файлы:

| Путь | Содержимое |
|---|---|
| `/usr/bin/homed-bt` | бинарник службы |
| `/etc/homed/homed-bt.conf` | конфигурация (JSON или YAML); сохраняется при обновлении и удалении |
| `/usr/share/homed-web/plugin/` | плагин homed-web (`js/bt.js`, `html/bt/`) |
| `/etc/init.d/homed-bt` (OpenWrt) или `homed-bt.service` (systemd) | служба, включается и запускается при установке |
| `/opt/homed-bt/database.json` | база устройств (`database_path`), создаётся при работе |

Для локального адаптера нужен работающий Bluetooth-стек BlueZ с доступом к D-Bus. Плагину нужен homed-web с поддержкой плагинов.

### Релизы и nightly

- [Релизы](https://github.com/avaksru/ble2homed/releases): версии с тегами `v*`.
- [`nightly`](https://github.com/avaksru/ble2homed/releases/tag/nightly): pre-release, пересобирается из каждого коммита `main`.

Файлы релиза:

- `homed-bt-linux-<arch>.tar.gz` для amd64, arm64, armv7, mips, mipsle, mips64, riscv64, ppc64le, s390x
- `homed-bt_<version>_<arch>.ipk` для OpenWrt до 24.10
- `homed-bt_<version>_<arch>.apk` для OpenWrt 25.12+
- `homed-bt_<version>_<arch>.deb` для Debian/Ubuntu
- `SHA256SUMS`: `sha256sum -c SHA256SUMS --ignore-missing`

### OpenWrt (.ipk)

```sh
opkg install /tmp/homed-bt_*_<arch>.ipk
/etc/init.d/homed-bt restart
logread -e homed-bt
```

### OpenWrt 25.12+ (.apk)

```sh
cat /etc/apk/arch
apk add --allow-untrusted /tmp/homed-bt_*_<arch>.apk
```

### Debian / Ubuntu (.deb)

```sh
sudo apt install ./homed-bt_*_<arch>.deb
journalctl -u homed-bt -f
```

### install.sh (любой Linux с systemd или OpenWrt)

Универсальный скрипт установки, обновления и удаления `homed-bt`. Скачивает релиз с GitHub, проверяет SHA256-суммы, устанавливает бинарник в `/usr/bin/homed-bt`, конфигурацию в `/etc/homed/homed-bt.conf`, плагин homed-web в `/usr/share/homed-web/plugin/` и настраивает службу (systemd на обычном Linux, procd на OpenWrt).

#### Быстрая установка

```sh
curl -fsSL https://github.com/avaksru/ble2homed/releases/latest/download/install.sh | sh
```

Или, если `curl` недоступен:

```sh
wget -qO- https://github.com/avaksru/ble2homed/releases/latest/download/install.sh | sh
```

#### Требования

- Права root (запускайте под `sudo` или от root)
- `curl` или `wget`
- systemd (обычный Linux) или OpenWrt с procd
- Для проверки контрольных сумм: `sha256sum` или `openssl`

#### Синтаксис

```sh
install.sh [install|uninstall] [опции]
```

| Опция | Переменная окружения | Описание |
|-------|----------------------|----------|
| `install` | — | Установить или обновить `homed-bt` (действие по умолчанию) |
| `uninstall` | — | Удалить `homed-bt` |
| `--repo OWNER/NAME` | `REPO` | Репозиторий GitHub с релизами (по умолчанию `avaksru/ble2homed`) |
| `--version VERSION` | `VERSION` | Версия: `latest`, `nightly` или тег релиза (по умолчанию `latest`) |
| `--no-start` | — | Установить, но не запускать службу |
| `--purge` | — | При удалении также удалить `/etc/homed/homed-bt.conf` |
| `--force` | — | Установить, даже если `homed-bt` уже установлен как пакет (`.ipk`, `.apk`, `.deb`) |
| `-h`, `--help` | — | Показать справку |

#### Примеры

Установка последней стабильной версии:

```sh
curl -fsSL https://github.com/avaksru/ble2homed/releases/latest/download/install.sh | sh
```

Установка nightly-сборки:

```sh
curl -fsSL https://github.com/avaksru/ble2homed/releases/download/nightly/install.sh | sh -s -- --version nightly
```

Установка конкретного тега:

```sh
curl -fsSL https://github.com/avaksru/ble2homed/releases/download/v1.2.3/install.sh | sh -s -- --version v1.2.3
```

Установка без автозапуска службы:

```sh
curl -fsSL https://github.com/avaksru/ble2homed/releases/latest/download/install.sh | sh -s -- --no-start
```

Удаление:

```sh
curl -fsSL https://github.com/avaksru/ble2homed/releases/latest/download/install.sh | sh -s -- uninstall
```

Удаление с удалением конфигурации:

```sh
curl -fsSL https://github.com/avaksru/ble2homed/releases/latest/download/install.sh | sh -s -- uninstall --purge
```

Локальный запуск (скачать скрипт один раз и запускать с опциями):

```sh
wget https://github.com/avaksru/ble2homed/releases/download/nightly/install.sh
sudo sh install.sh --version nightly --no-start
```

#### После установки

Скрипт размещает файлы по путям из таблицы в начале раздела «Установка»: бинарник — `/usr/bin/homed-bt`, конфигурация — `/etc/homed/homed-bt.conf` (не перезаписывается при обновлении), плагин homed-web — `/usr/share/homed-web/plugin/`, служба — systemd-юнит или проcd-скрипт на OpenWrt.

После установки отредактируйте подключение к брокеру и источники в `/etc/homed/homed-bt.conf` (см. раздел «Конфигурация») и перезапустите службу.

#### Управление службой

**systemd:**

```sh
sudo systemctl start homed-bt
sudo systemctl enable homed-bt
sudo systemctl status homed-bt
sudo journalctl -u homed-bt -f
```

**OpenWrt (procd):**

```sh
/etc/init.d/homed-bt start
/etc/init.d/homed-bt enable
/etc/init.d/homed-bt status
logread -f -e homed-bt
```

При изменении конфигурации перезапустите службу (`systemctl restart homed-bt` или `/etc/init.d/homed-bt restart`).

### Сборка из исходников

Нужен Go 1.22 или новее:

```sh
git clone https://github.com/avaksru/ble2homed.git && cd ble2homed
go build -o homed-bt ./cmd/ble2homed
./homed-bt -config /etc/homed/homed-bt.conf
```

## ⚙️ Конфигурация

Файл конфигурации может быть в формате YAML или JSON. Путь задаётся ключом `-config`; без него сначала ищется `/etc/homed/homed-bt.conf`, затем `homed-bt.conf`, `config.yaml`, `config.yml`, `config.json` в текущем каталоге и в `configs/`. Старое имя `homed-ble.conf` и ключ `ble` поддерживаются для миграции.

### Пример конфигурации homed-bt.conf

```json
{
  "log": { "level": "warn", "file_path": "", "max_size": 10, "max_backups": 3, "max_age": 28, "compress": true },
  "history": { "enabled": false },
  "bt": { "enabled": true, "scan_interval": 0, "restart_pause": 0, "itag_names": ["iTAG"] },
  "sources": [
    { "host": "192.168.1.50" },
    { "host": "192.168.1.51", "name": "bedroom", "key": "BASE64_KEY" }
  ],
  "adv2eth": [
    { "host": "192.168.1.60", "name": "garage" }
  ],
  "discovery": { "mdns": true, "interfaces": ["br-lan"] },
  "web": { "enabled": false, "port": 8081 },
  "presence_timeout": 60,
  "mqtt_host": "tcp://127.0.0.1:1883",
  "mqtt_prefix": "homed",
  "mqtt": { "username": "homed", "password": "CHANGE_ME", "client_id": "homed-bt-CHANGE_ME", "qos": 1 },
  "homeassistant": { "enabled": false, "prefix": "homeassistant", "status": "homeassistant/status" }
}
```

### Основные поля

| Поле | Назначение |
|---|---|
| `mqtt_host` | адрес брокера, например `tcp://127.0.0.1:1883` |
| `mqtt_prefix` | префикс топиков HOMEd (по умолчанию `homed`) |
| `mqtt` | авторизация: `username`, `password`, `client_id`, `qos` |
| `bt.enabled` | локальный адаптер: `false` выключает; без ключа адаптер включён |
| `bt.name` | пользовательское название Bluetooth-адаптера |
| `bt.scan_interval`, `bt.restart_pause` | интервалы сканирования в секундах |
| `sources` | список ESPHome Bluetooth proxy |
| `adv2eth` | список источников WCHBLE2ETH по TCP (порт по умолчанию `1000`) |
| `discovery` | автообнаружение прокси по mDNS |
| `database_path` | файл базы устройств, по умолчанию `/opt/homed-bt/database.json` |
| `presence_timeout` | через сколько секунд устройство считается offline; `0` — не проверяется |
| `log` | `level` (`debug`, `info`, `warn`, `error`), `file_path` (по умолчанию `/var/log/homed-bt/homed-bt.log`), `max_size`, `max_backups`, `max_age`, `compress` |
| `web` | собственный веб интерфейс: `enabled` (по умолчанию `false`), `port` (по умолчанию `8081`) |
| `history` | `enabled`, `intervals` |
| `homeassistant` | обнаружение в Home Assistant: `enabled`, `prefix`, `status` |

При ручном добавлении или редактировании устройства список Exposes сохраняется
и публикуется сразу. Статус присутствия обновляется по полученным BLE-пакетам:
ручное добавление не подтверждает, что устройство находится в зоне приёма.

Для совместимости с HOMEd Recorder статус `homed/status/bt` содержит для
каждого устройства одинаковые `id` и `address` с нормализованным MAC-адресом.
В Recorder нужно отдельно добавить записываемые свойства устройства.

### Авторизация в MQTT-брокере

Если в `mosquitto.conf` включено `allow_anonymous false`, задайте учётные данные во вложенном объекте `mqtt`:

- `mqtt.username` — логин
- `mqtt.password` — пароль
- `mqtt.client_id` — идентификатор клиента
- `mqtt.qos` — QoS, по умолчанию `1`

### Интервалы BLE-сканирования

Параметры в секундах:

- `bt.scan_interval` — длительность цикла сканирования. `0` — непрерывное сканирование.
- `bt.restart_pause` — пауза между циклами.

Для Geniatech GTW360 с модулем Ampak AP6255 рекомендуется `"scan_interval": 10, "restart_pause": 10`.

### ESPHome Bluetooth proxy

```json
"sources": [
  { "host": "192.168.1.50" },
  { "host": "proxy-kitchen.lan", "port": 6053, "name": "kitchen", "keepalive": 20 },
  { "host": "192.168.1.51", "name": "bedroom", "key": "BASE64_ENCRYPTION_KEY_OF_THE_DEVICE" }
]
```

- `host` (обязательно) — IP-адрес или имя хоста прокси; `port` — порт API, по умолчанию `6053`.
- `key` — ключ шифрования устройства в base64.

### WCHBLE2ETH (CH32V208W)

Устройство с прошивкой [WCHBLE2ETH adv2eth](https://github.com/pvvx/WCHBLE2ETH/tree/master/adv2eth) передаёт BLE-рекламу по TCP. Добавьте его адрес в отдельный список `adv2eth`:

```json
{
  "bt": { "enabled": false },
  "adv2eth": [
    { "host": "192.168.1.60", "name": "garage" }
  ]
}
```

`host` — IP-адрес или имя устройства, `port` — TCP-порт (по умолчанию `1000`), `name` — необязательное имя источника. Закрепите адрес платы в DHCP, чтобы он не менялся. Источник переподключается автоматически. `bt.enabled: false` отключает локальный Bluetooth-адаптер; источники ESPHome и WCHBLE2ETH при этом продолжают работать.

Плата передаёт сырые BLE-рекламы, а `homed-bt` разбирает только форматы, поддержанные его BLE-парсером. Для добавления новых устройств используйте обычный режим `permitJoin` HOMEd. Устройство не поддерживает подключение к датчикам по GATT.

### Автообнаружение прокси (mDNS)

```json
"discovery": {
  "mdns": true, "interfaces": ["br-lan"], "interval": 60, "forget_after": 3600,
  "include": ["xzg-*", "bt-proxy-*"], "exclude": ["*-test"],
  "keys": { "living-room-proxy": "BASE64_ENCRYPTION_KEY_OF_THE_DEVICE" },
  "passive_scan": false, "keepalive": 20
}
```

## 📄 Лицензия

MIT