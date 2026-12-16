# ble2homed - BLE to MQTT Bridge

Полноценный BLE для интеграции Bluetooth Low Energy устройств в экосистему HOMEd.

Сканирует эфир, парсит рекламные пакеты и публикует все данные в MQTT по стандарту HOMEd.

## ✅ Основные возможности

- Фоновое сканирование BLE устройств (непрерывно или циклами)
- Источники рекламных пакетов: локальный Bluetooth-адаптер, несколько ESPHome Bluetooth proxy, автообнаружение прокси по mDNS
- Несколько источников работают параллельно: дубликаты отбрасываются, устройство приписывается источнику с лучшим RSSI
- Парсинг рекламных данных без подключения (данные производителя и сервисов, iTAG, iBeacon, Eddystone, JSON от Home Assistant / Puck.js)
- Полная совместимость с протоколом HOMEd; автоматическое обнаружение устройств в веб интерфейсе HOMEd и в Home Assistant
- Отдельные топики для каждого сенсора (совместимо с recorder)
- Опциональный веб интерфейс для мониторинга и плагин для homed-web
- Поддержка конфигурации в форматах YAML и JSON
- Низкое потребление ресурсов

## 🚀 Установка

Все варианты (архив, `.ipk`, `.apk`, `.deb`, `install.sh`) ставят одни и те же файлы:

| Путь | Содержимое |
|---|---|
| `/usr/bin/homed-ble` | бинарник службы |
| `/etc/homed/homed-ble.conf` | конфигурация (JSON или YAML); сохраняется при обновлении и удалении |
| `/usr/share/homed-web/plugin/` | плагин homed-web (`js/ble.js`, `html/ble/`) |
| `/etc/init.d/homed-ble` (OpenWrt) или `homed-ble.service` (systemd) | служба, включается и запускается при установке |
| `/opt/homed-ble/database.json` | база устройств (`database_path`), создаётся при работе |

Для локального адаптера нужен работающий Bluetooth-стек BlueZ с доступом к D-Bus (зависимости в пакетах не объявлены, стек ставится отдельно); без адаптера ble2homed работает только с прокси. Плагину нужен homed-web с поддержкой плагинов (загружает `plugin/js`): проверен homed-web 2.25.2, в homed-web 2.9.4 поддержки плагинов нет; после установки перезагрузите страницу, без homed-web файлы плагина никак себя не проявляют. Для `install.sh` нужны `curl` или `wget` с HTTPS.

### Релизы и nightly

- [Релизы](https://github.com/avaksru/ble2homed/releases): версии с тегами `v*`.
- [`nightly`](https://github.com/avaksru/ble2homed/releases/tag/nightly): pre-release, пересобирается из каждого коммита `main` (тег `nightly` перемещается на этот коммит). В описании — коммит, дата, версия (`homed-ble -version` печатает `nightly-<дата>-<коммит>`) и размеры бинарников. Может быть нестабильным.

Файлы релиза:

- `ble2homed-linux-<arch>.tar.gz` для amd64, arm64, armv7, mips, mipsle (оба softfloat), mips64, riscv64, ppc64le, s390x: `homed-ble`, `homed-ble.conf`, `homed-web/`;
- `homed-ble_<version>_<arch>.ipk` для OpenWrt до 24.10 включительно (opkg);
- `homed-ble_<version>_<arch>.apk` для OpenWrt 25.12+ (apk);
- `homed-ble_<version>_<arch>.deb` для Debian/Ubuntu (amd64, arm64, armhf);
- `SHA256SUMS`: `sha256sum -c SHA256SUMS --ignore-missing`.

### OpenWrt (.ipk)

Узнайте архитектуру пакета командой `opkg print-architecture` (строка с наибольшим приоритетом, например `arm_cortex-a7_neon-vfpv4`), скачайте подходящий `.ipk` и установите:

```sh
opkg install /tmp/homed-ble_*_arm_cortex-a7_neon-vfpv4.ipk
/etc/init.d/homed-ble restart   # после правки /etc/homed/homed-ble.conf
logread -e homed-ble            # журнал
opkg remove homed-ble           # изменённая конфигурация сохраняется
```

Пакеты собраны для `x86_64`, `aarch64_generic`, `aarch64_cortex-a53`, `aarch64_cortex-a72`, `aarch64_cortex-a76`, `arm_cortex-a5_vfpv4`, `arm_cortex-a7_neon-vfpv4`, `arm_cortex-a7_vfpv4`, `arm_cortex-a8_vfpv3`, `arm_cortex-a9_neon`, `arm_cortex-a9_vfpv3-d16`, `arm_cortex-a15_neon-vfpv4`, `mips_24kc`, `mips_mips32`, `mipsel_24kc`, `mipsel_74kc`, `mipsel_mips32`. Они собираются в CI без OpenWrt SDK (`tools/mkpkg`) и работают с opkg (OpenWrt до 24.10; для 25.12+ см. [.apk](#openwrt-2512-apk)). Для остальных целей используйте `install.sh` или архив. При обновлении изменённый `/etc/homed/homed-ble.conf` сохраняется, новый default кладётся рядом как `homed-ble.conf-opkg`.

### OpenWrt 25.12+ (.apk)

В OpenWrt 25.12 opkg заменён на apk (apk-tools v3). Скачайте `.apk` для архитектуры из `/etc/apk/arch` (имена те же, что у `.ipk`) и установите. Пакеты не подписаны ключом OpenWrt, поэтому apk нужен `--allow-untrusted` (сверьте файл с `SHA256SUMS`):

```sh
cat /etc/apk/arch
apk add --allow-untrusted /tmp/homed-ble_*_aarch64_cortex-a53.apk
apk del homed-ble               # изменённая конфигурация сохраняется
```

Архитектуры те же, что у `.ipk`; версии следуют правилам apk (nightly `2.0.0_git202612091530` вместо `2.0.0+nightly202612091530.abc1234`). При обновлении изменённый `/etc/homed/homed-ble.conf` сохраняется, новый default кладётся рядом как `homed-ble.conf.apk-new`.

### Debian / Ubuntu (.deb)

```sh
sudo apt install ./homed-ble_*_arm64.deb
journalctl -u homed-ble -f
sudo apt remove homed-ble       # конфигурация сохраняется; purge удаляет её
```

### install.sh (любой Linux с systemd или OpenWrt)

```sh
# последний релиз (если релизов нет — nightly); на хостах с systemd — через sudo
curl -fsSL https://github.com/avaksru/ble2homed/releases/latest/download/install.sh | sh
# nightly или заданный релиз
curl -fsSL https://github.com/avaksru/ble2homed/releases/download/nightly/install.sh | sudo sh -s -- --version nightly
# сборка форка: ссылка на его релиз и --repo
curl -fsSL https://github.com/OWNER/ble2homed/releases/download/nightly/install.sh | sudo sh -s -- --repo OWNER/ble2homed --version nightly
# удалить (конфигурация сохраняется, кроме случая с --purge)
sh install.sh uninstall
```

Параметры (или переменные окружения): `--repo OWNER/NAME` (`REPO`, по умолчанию `avaksru/ble2homed`, например форк), `--version latest|nightly|<tag>` (`VERSION`), `--no-start`, `--purge`, `--force`. Скрипт выбирает архив под машину (`uname -m`; порядок байтов MIPS — из заголовка ELF), сверяет его с `SHA256SUMS`, никогда не перезаписывает существующий `/etc/homed/homed-ble.conf`, копирует плагин, если есть `/usr/share/homed-web`, и настраивает службу systemd или procd. Установку из пакета `.ipk`/`.deb` скрипт отказывается трогать (используйте пакетный менеджер). На OpenWrt 25.12+ (apk без opkg) он ставит `.apk`-пакет релиза (`apk add --allow-untrusted` после проверки `SHA256SUMS`); `uninstall` выполняет `apk del`.

После установки задайте подключение к брокеру и источники в `/etc/homed/homed-ble.conf` (см. [Справочник полей](#справочник-полей)) и перезапустите службу. Журнал по умолчанию пишется в stderr (`log.file_path` пуст) и попадает в `logread` / `journalctl`.

На OpenWrt пакет `.ipk`/`.apk` также добавляет в LuCI страницу **HOMEd → BLE Service Configuration** (редактор `/etc/homed/homed-ble.conf`; JSON проверяется перед сохранением, файл остаётся с правами 0600). После сохранения примените изменения: `/etc/init.d/homed-ble reload` (это перезапуск службы).

### Сборка из исходников

Нужен Go 1.22 или новее:

```sh
git clone https://github.com/avaksru/ble2homed.git && cd ble2homed
go build -o homed-ble ./cmd/ble2homed
# кросс-компиляция, например для little-endian MIPS-роутера
CGO_ENABLED=0 GOOS=linux GOARCH=mipsle GOMIPS=softfloat go build -trimpath -ldflags "-s -w" -o homed-ble ./cmd/ble2homed
# пакеты для одной платформы: scripts/package.sh linux-mipsle homed-ble 2.0.0 dist
./homed-ble -config /etc/homed/homed-ble.conf
./homed-ble -version
```

## ⚙️ Конфигурация

Файл конфигурации может быть в формате YAML или JSON. Путь задаётся ключом `-config`; без него ищется `/etc/homed/homed-ble.conf`, затем `homed-ble.conf`, `config.yaml`, `config.yml`, `config.json` в текущем каталоге и в `configs/`.

### Пример конфигурации homed-ble.conf

```json
{
  "log": { "level": "warn", "file_path": "", "max_size": 10, "max_backups": 3, "max_age": 28, "compress": true },
  "history": { "enabled": false },
  "ble": { "scan_interval": 0, "restart_pause": 0, "itag_names": ["iTAG"] },
  "sources": [],
  "web": { "enabled": false, "port": 8081 },
  "presence_timeout": 60,
  "mqtt_host": "tcp://127.0.0.1:1883",
  "mqtt_prefix": "homed",
  "mqtt": { "username": "homed", "password": "CHANGE_ME", "client_id": "homed-ble-CHANGE_ME", "qos": 1 },
  "homeassistant": { "enabled": false, "prefix": "homeassistant", "status": "homeassistant/status" }
}
```

### Справочник полей

| Поле | Назначение |
|---|---|
| `mqtt_host` | адрес брокера, например `tcp://127.0.0.1:1883`; имеет приоритет над `mqtt.broker` |
| `mqtt` | авторизация и сессия: `username`, `password`, `client_id`, `qos` (см. ниже) |
| `mqtt_prefix` | префикс топиков HOMEd (`homed`); задавайте явно: без него часть топиков публикуется с другим префиксом |
| `ble.enabled` | локальный адаптер: `false` выключает; без ключа адаптер включён |
| `ble.scan_interval`, `ble.restart_pause` | интервалы сканирования, в секундах (см. ниже) |
| `ble.filter_macs`, `ble.itag_names` | обрабатывать только перечисленные MAC-адреса; имена, по которым устройство распознаётся как брелок iTAG (по умолчанию `["iTAG"]`) |
| `ble.disable_eddystone`, `ble.disable_ibeacon`, `ble.disable_json_parsing`, `ble.disable_manufacturer_raw` | отключить соответствующий вид парсинга |
| `sources` | список ESPHome Bluetooth proxy (см. ниже) |
| `discovery` | автообнаружение прокси по mDNS (см. ниже) |
| `only_known_devices`, `database_path` | публиковать только устройства из базы (по умолчанию `true`; новые добавляются через permitJoin); файл базы, по умолчанию `/opt/homed-ble/database.json` |
| `log` | `level` (`debug`, `info`, `warn`, `error`, по умолчанию `info`), `file_path` (пусто — только консоль), `max_size` (МБ), `max_backups`, `max_age` (дни), `compress` |
| `presence_timeout` | через сколько секунд без рекламных пакетов устройство считается offline; `0` или без ключа — не проверяется (для отдельного устройства из базы может быть задан свой) |
| `web` | собственный веб интерфейс: `enabled` (по умолчанию `false`), `port` (по умолчанию `8090`) |
| `history` | `enabled`, `intervals` (по умолчанию `1m`, `10m`, `1h`, `24h`, `7d`) |
| `homeassistant` | обнаружение в Home Assistant: `enabled` (по умолчанию `false`), `prefix` (`homeassistant`), `status` (`homeassistant/status`) |

### Авторизация в MQTT-брокере

Если в `mosquitto.conf` включено `allow_anonymous false`, учётные данные нужно задать во вложенном объекте `mqtt`:

- `mqtt.username` — логин;
- `mqtt.password` — пароль;
- `mqtt.client_id` — идентификатор клиента;
- `mqtt.qos` — QoS для публикаций и LWT, по умолчанию `1`.

Поля `mqtt_user` / `mqtt_password` на верхнем уровне не поддерживаются. `mqtt_host` задаёт адрес брокера и имеет приоритет над `mqtt.broker`, поэтому адрес достаточно указать один раз.

Не рекомендуется встраивать логин и пароль прямо в `mqtt_host` вида `tcp://user:pass@host:1883`: Paho понимает такую форму, но пароль хранится в открытом виде в конфиге и требует percent-кодирования спецсимволов. В логах userinfo маскируется, но явные поля `mqtt.username` / `mqtt.password` всё равно предпочтительнее.

Пример `mosquitto.conf`:

```conf
allow_anonymous false
password_file /etc/mosquitto/passwd
acl_file /etc/mosquitto/acl
```

Пример ACL:

```conf
user homed
topic readwrite homed/#
```

Если включён `per_listener_settings true`, `password_file` и `acl_file` должны быть заданы внутри listener'а, к которому подключается `ble2homed`.

MQTT-клиент использует постоянную сессию (`SetCleanSession(false)`). Поэтому `client_id` должен быть уникальным для каждой системы: при одинаковом ID (по умолчанию `ble2homed`) брокер разрывает предыдущее соединение, публикует LWT `homed/service/ble = offline` и подписка может не восстановиться. При проблеме `Session taken over` очистите persistent-сессию mosquitto или перезапустите брокер.

### Интервалы BLE-сканирования

Параметры задаются в секундах:

- `ble.scan_interval` — длительность одного цикла сканирования. `0` означает непрерывное сканирование без таймаута.
- `ble.restart_pause` — пауза между циклами. Имеет смысл только при `scan_interval > 0`.

Для шлюзов Geniatech GTW360 с модулем Ampak AP6255 (Broadcom BCM43455), где Wi‑Fi и BLE делят 2,4 ГГц и общую антенну, рекомендуется:

```json
"ble": {
  "scan_interval": 10,
  "restart_pause": 10
}
```

| `scan_interval` | `restart_pause` | Поведение |
|---:|---:|---|
| `10` | `10` | Рекомендуется: 10 с сканирования, 10 с паузы для Wi‑Fi |
| `15` | `5` | Больше свежести BLE, меньше запаса для Wi‑Fi |
| `0` | `0` | Непрерывное сканирование; также работает, но без пауз |

### ESPHome Bluetooth proxy

Кроме локального адаптера, ble2homed может получать сырые рекламные пакеты от ESPHome Bluetooth proxy через нативный API (TCP-порт 6053), с шифрованием и без. Прокси должен сообщать флаг возможности передачи сырых рекламных пакетов (raw advertisements).

```json
"sources": [
  { "host": "192.168.1.50" },
  { "host": "proxy-kitchen.lan", "port": 6053, "name": "kitchen", "keepalive": 20, "passive_scan": false },
  { "host": "192.168.1.51", "name": "bedroom", "key": "BASE64_ENCRYPTION_KEY_OF_THE_DEVICE" }
]
```

- `host` (обязательно) — IP-адрес или имя хоста прокси; `port` — порт нативного API, по умолчанию `6053`.
- `name` — ID источника; используется в журнале, в поле `source` устройств и в `status/ble`. По умолчанию — имя, которое сообщает устройство.
- `keepalive` — интервал ping в секундах (5–3600, по умолчанию `20`); `passive_scan` — держать сканер прокси в пассивном режиме вместо запроса активного сканирования.
- `key` — ключ шифрования устройства (`key` в `api.encryption` его конфигурации ESPHome), в base64. С ключом соединение шифруется (Noise), без ключа — открытое. Ключ источника и настройка устройства должны совпадать: устройство с ключом отказывает источнику без ключа, а устройство без ключа не принимает источник, который ключ передаёт. Оба случая пишутся в журнал как ошибка с описанием несовпадения и повторяются, как и недоступный прокси. Ключ в журнал никогда не пишется.

Все источники работают параллельно; недоступный прокси повторяется с ростом паузы (от 2 с до 5 мин).

### Автообнаружение прокси (mDNS)

Вместо перечисления прокси в `sources` (или в дополнение к нему) ble2homed может находить их в локальной сети: устройства ESPHome объявляют себя через mDNS как `_esphomelib._tcp`. Обнаружение по умолчанию выключено; включается так:

```json
"discovery": {
  "mdns": true, "interfaces": ["br-lan"], "interval": 60, "forget_after": 3600,
  "include": ["xzg-*", "bt-proxy-*"], "exclude": ["*-test"],
  "keys": { "living-room-proxy": "BASE64_ENCRYPTION_KEY_OF_THE_DEVICE" },
  "passive_scan": false, "keepalive": 20
}
```

- `mdns` — включает обнаружение; `interval` — секунды между запросами (не меньше 10, по умолчанию `60`).
- `interfaces` — сетевые интерфейсы, на которые отправляется запрос (на OpenWrt обычно `br-lan`); пусто — интерфейс, который система выбирает для multicast. Используется только IPv4.
- `forget_after` — через сколько секунд удаляется источник устройства, которое offline и больше не отвечает на mDNS (по умолчанию `3600`; `-1` — держать до перезапуска).
- `include` / `exclude` — glob-шаблоны (`*`, `?`, `[...]`, без учёта регистра) для mDNS-имени устройства; при заданном `include` используются только совпадающие устройства, `exclude` всегда имеет приоритет.
- `keys` — ключи шифрования API (base64) по mDNS-имени, friendly name или MAC-адресу устройства (`"aa:bb:cc:dd:ee:ff"` или `"aabbccddeeff"`). Ключи в журнал не пишутся.
- `passive_scan`, `keepalive` — как у источника в `sources`, применяются ко всем найденным.

Каждое ответившее устройство становится источником с `"discovered": true` в `status/ble`; его ID — mDNS-имя (например `xzg-210f`), адрес и порт берутся из ответа mDNS.

- **Настроенные прокси не дублируются.** Устройство, чей адрес, имя хоста, ID источника или MAC-адрес совпадает с записью в `sources`, остаётся за этой записью.
- **Не каждое устройство ESPHome — Bluetooth proxy.** Устройство подключается один раз; если его `DeviceInfo` не сообщает возможность передачи сырых рекламных пакетов, источник остаётся в списке offline с `not a Bluetooth proxy` и повторно не подключается (до смены версии прошивки или перезапуска ble2homed). Такие устройства можно отсечь через `include`/`exclude`.
- **Шифрование.** Устройство, которое объявляет `api_encryption` и не имеет записи в `keys`, не подключается вовсе; его источник offline с `no key: the device uses API encryption; add its key to discovery.keys`. То же происходит, когда устройство без ключа фактически требует шифрования.
- **Исчезнувшее устройство** сохраняет свой источник: оно показывается offline и само переподключается, когда вернётся. Источник удаляется только после `forget_after` без ответа mDNS в offline. **Новый адрес** (DHCP) отслеживается: когда источник offline и устройство отвечает с другого адреса, источник пересоздаётся там с тем же ID.

mDNS-клиент — [hashicorp/mdns](https://github.com/hashicorp/mdns): avahi или umdns на хосте не нужны, но файрвол должен пропускать multicast UDP на порт 5353 в выбранном интерфейсе (зона `lan` OpenWrt по умолчанию пропускает). Он добавляет около 0,65 MB к stripped-бинарнику linux/mipsle.

### Несколько источников: локальный адаптер + прокси или только прокси

Поддерживаются две схемы:

- **Локальный адаптер + прокси** — роутер со встроенным Bluetooth-адаптером и любое число прокси. Не задавайте `ble.enabled` (или оставьте `true`) и перечислите прокси в `sources`. Адаптер — такой же источник, как прокси, с ID `local`.
- **Только прокси** — хост без Bluetooth. Задайте `"ble": {"enabled": false}`: адаптер вообще не открывается (нет обращений к BlueZ/D-Bus и ошибок сканера). Если `ble.enabled` не задан, а адаптера нет, это один раз пишется в журнал как предупреждение, и работают только прокси.

Каждый источник подключается и переподключается самостоятельно. Когда одно устройство слышат несколько источников:

- **Дедупликация** — одинаковый рекламный пакет (тот же MAC и те же данные производителя и сервисов), полученный от нескольких источников или повторённый одним источником в течение 2 с, обрабатывается один раз.
- **Лучший источник** — устройство приписывается источнику, который слышит его лучше, по скользящему среднему RSSI. Другому источнику нужно превзойти его более чем на 6 дБ, чтобы устройство между двумя прокси не «прыгало»; источник, который не слышал устройство 30 с, больше не учитывается.

Топики устройств получают дополнительные поля:

- `fd/ble/<device>` — `rssi` и `source` (ID лучшего источника);
- `device/ble/<device>` — `{"lastSeen":…, "status":"online", "source":"kitchen"}` (RSSI публикуется один раз — в `fd/ble/<device>`).

В `status/ble` есть список `sources` — по записи на источник: `id`, `type` (`local` или `esphome`), `online`, `host`, имя, версия и модель прокси (`name`, `version`, `model`), `featureFlags`, `encrypted` (Noise), `rate`, `total`, `lastSeen`, `since`, `lastError`. Список публикуется, когда источник становится online или offline, и обновляется каждую минуту. `rate` — рекламных пакетов в секунду от источника до дедупликации, `total` — количество с момента запуска, `lastSeen` и `since` (последняя смена состояния) — время Unix.

У каждого устройства в `status/ble` есть `links` — источники, слышавшие его за последние 5 минут, и усреднённый RSSI каждого: `"links": {"local": -78, "kitchen": -61}`. Новый или пропавший источник публикуется сразу, значения RSSI — с ежеминутным обновлением.

### Плагин homed-web

`homed-web/plugin` — плагин веб интерфейса HOMEd; `install.sh` и пакеты `.ipk`/`.apk`/`.deb` ставят его в `/usr/share/homed-web/plugin`. Требования к версии homed-web — в разделе «Установка».

- **Список устройств** — колонки `Source` (лучший источник устройства), `RSSI` (зелёный от −70 dBm и выше, оранжевый до −85 dBm, красный ниже) и `Seen`.
- **Страница устройства** — источник и время последнего контакта; RSSI показывается один раз, в списке exposes, с теми же цветами.
- **Map** (меню) — карта как у ZigBee в homed-web (тот же d3-граф): звезда — локальный адаптер, треугольники — прокси (бледные — offline), круги — устройства. Линия означает, что источник слышит устройство, подпись и цвет — его RSSI. Карта строится из `links` при открытии и не показывает активность в реальном времени.
- **Sources** (меню) — источники из `status/ble`: состояние online, тип, адрес прокси, имя/версия/модель ESPHome, feature flags (список — при наведении), шифрование Noise, рекламных пакетов в секунду, последний пакет и последняя ошибка. Перестраивается по каждому сообщению `status/ble` (при смене состояния и каждую минуту).

Сообщения старых версий ble2homed без `rssi`, `source`, `sources` или `links` показываются с пустым значением. Тесты вспомогательных функций форматирования: `node --test test/web/`.

## 📄 Лицензия

MIT
