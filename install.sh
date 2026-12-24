#!/bin/sh
# Install, update or remove homed-bt on Linux (systemd) and OpenWrt (procd).
#
#   install.sh [install|uninstall] [options]
#
# Options (or environment variables):
#   --repo OWNER/NAME   GitHub repository with the releases   (REPO, default avaksru/ble2homed)
#   --version VERSION   latest, nightly or a release tag       (VERSION, default latest)
#   --no-start          install but do not start the service
#   --purge             uninstall: also remove /etc/homed/homed-bt.conf
#   --force             install even if homed-bt is installed as an .ipk/.deb package
#
# Examples:
#   curl -fsSL https://github.com/avaksru/ble2homed/releases/latest/download/install.sh | sh
#   curl -fsSL https://github.com/avaksru/ble2homed/releases/download/nightly/install.sh | sh -s -- --version nightly
#   sh install.sh uninstall
#
# The binary goes to /usr/bin/homed-bt, the configuration to
# /etc/homed/homed-bt.conf (an existing one is never overwritten) and the
# homed-web plugin to /usr/share/homed-web/plugin when homed-web is installed.
# On OpenWrt 25.12+ (apk instead of opkg) the release's .apk package is
# installed with apk instead (uninstall: apk del).
# Downloads are checked against the release's SHA256SUMS.
set -eu

APP=homed-bt
REPO=${REPO:-avaksru/ble2homed}
VERSION=${VERSION:-latest}
BIN=/usr/bin/$APP
CONF_DIR=/etc/homed
CONF=$CONF_DIR/$APP.conf
WEB_DIR=/usr/share/homed-web
UNIT=/etc/systemd/system/$APP.service
INIT=/etc/init.d/$APP
ACTION=install
START=1
PURGE=0
FORCE=0
TMP=""

info() { printf '%s\n' "$*"; }
warn() { printf 'Warning: %s\n' "$*" >&2; }
die() {
	printf 'Error: %s\n' "$*" >&2
	exit 1
}
cleanup() { [ -z "$TMP" ] || rm -rf "$TMP"; }
trap cleanup EXIT
trap 'exit 1' INT TERM

usage() {
	sed -n '2,21p' "$0" 2>/dev/null | sed 's/^# \{0,1\}//' || true
	exit "${1:-0}"
}

while [ "$#" -gt 0 ]; do
	case "$1" in
	install | uninstall) ACTION=$1 ;;
	--repo)
		[ "$#" -ge 2 ] || die "--repo needs a value"
		REPO=$2
		shift
		;;
	--repo=*) REPO=${1#*=} ;;
	--version)
		[ "$#" -ge 2 ] || die "--version needs a value"
		VERSION=$2
		shift
		;;
	--version=*) VERSION=${1#*=} ;;
	--no-start) START=0 ;;
	--purge) PURGE=1 ;;
	--force) FORCE=1 ;;
	-h | --help) usage 0 ;;
	*)
		warn "unknown argument: $1"
		usage 2
		;;
	esac
	shift
done

case "$REPO" in
*/*) ;;
*) die "--repo must look like OWNER/NAME, got '$REPO'" ;;
esac

[ "$(id -u)" = 0 ] || die "run as root (for example: curl ... | sudo sh)"

if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
	INIT_SYSTEM=systemd
elif [ -f /etc/rc.common ]; then
	INIT_SYSTEM=procd
else
	INIT_SYSTEM=none
fi

# fetch URL FILE
fetch() {
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL --retry 2 -o "$2" "$1"
	elif command -v wget >/dev/null 2>&1; then
		wget -q -O "$2" "$1"
	else
		die "neither curl nor wget is available (OpenWrt: opkg update && opkg install curl ca-bundle)"
	fi
}

# Release archive name suffix for this machine.
detect_arch() {
	m=$(uname -m)
	case "$m" in
	x86_64 | amd64) echo amd64 ;;
	aarch64 | arm64) echo arm64 ;;
	armv7* | armv8l) echo armv7 ;;
	riscv64) echo riscv64 ;;
	mips64*) echo mips64 ;;
	ppc64le) echo ppc64le ;;
	s390x) echo s390x ;;
	mips*)
		# uname -m says "mips" for both byte orders; read EI_DATA of an ELF binary.
		e=$(dd if=/bin/busybox bs=1 skip=5 count=1 2>/dev/null | od -An -tu1 | tr -d ' ')
		[ -n "$e" ] || e=$(dd if=/bin/sh bs=1 skip=5 count=1 2>/dev/null | od -An -tu1 | tr -d ' ')
		case "$e" in
		1) echo mipsle ;;
		2) echo mips ;;
		*) die "cannot detect the byte order of this MIPS system" ;;
		esac
		;;
	*) die "unsupported architecture: $m (builds: amd64, arm64, armv7, mips, mipsle, mips64, riscv64, ppc64le, s390x)" ;;
	esac
}

# Release tag for VERSION=latest: the newest non-prerelease release, else nightly.
resolve_version() {
	[ "$VERSION" = latest ] || {
		echo "$VERSION"
		return
	}
	if fetch "https://api.github.com/repos/$REPO/releases/latest" "$TMP/latest.json" 2>/dev/null; then
		tag=$(tr ',' '\n' <"$TMP/latest.json" | sed -n 's/^[[:space:]{]*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)
		if [ -n "$tag" ]; then
			echo "$tag"
			return
		fi
	fi
	warn "no release found in $REPO, using the nightly build"
	echo nightly
}

service_stop() {
	case "$INIT_SYSTEM" in
	systemd) systemctl stop "$APP" 2>/dev/null || true ;;
	procd) [ ! -x "$INIT" ] || "$INIT" stop 2>/dev/null || true ;;
	esac
}

service_stop_legacy() {
	case "$INIT_SYSTEM" in
	systemd) systemctl disable --now homed-ble.service 2>/dev/null || true ;;
	procd)
		if [ -x /etc/init.d/homed-ble ]; then
			/etc/init.d/homed-ble stop 2>/dev/null || true
			/etc/init.d/homed-ble disable 2>/dev/null || true
		fi
		;;
	esac
}

package_installed() {
	if command -v opkg >/dev/null 2>&1 && opkg status "$APP" 2>/dev/null | grep -q '^Status:.* installed'; then
		echo opkg
	elif use_apk && apk info -e "$APP" >/dev/null 2>&1; then
		echo apk
	elif command -v dpkg-query >/dev/null 2>&1 && dpkg-query -W -f='${Status}' "$APP" 2>/dev/null | grep -q 'ok installed'; then
		echo dpkg
	fi
}

# OpenWrt 25.12+ ships apk-tools v3 instead of opkg.
use_apk() {
	[ "$INIT_SYSTEM" = procd ] && [ -f /etc/apk/arch ] && command -v apk >/dev/null 2>&1 &&
		! command -v opkg >/dev/null 2>&1
}

# verify_sha256 <file> <name>: check <file> against $TMP/SHA256SUMS.
verify_sha256() {
	want=$(awk -v f="$2" '$2 == f || $2 == "*" f { print $1 }' "$TMP/SHA256SUMS")
	[ -n "$want" ] || die "$2 is not listed in SHA256SUMS"
	if command -v sha256sum >/dev/null 2>&1; then
		got=$(sha256sum "$1" | awk '{ print $1 }')
	else
		got=$(openssl dgst -sha256 "$1" | awk '{ print $NF }')
	fi
	[ "$got" = "$want" ] || die "checksum mismatch for $2 (expected $want, got $got)"
	info "Checksum OK"
}

# install_apk <tag> <base-url>: install the release's .apk package (OpenWrt 25.12+).
install_apk() {
	arch=$(cat /etc/apk/arch)
	fetch "$2/SHA256SUMS" "$TMP/SHA256SUMS" || die "download failed: $2/SHA256SUMS"
	asset=$(awk -v a="_$arch.apk" '{ f = $2; sub(/^\*/, "", f) } f ~ /^homed-bt_/ && substr(f, length(f) - length(a) + 1) == a { print f; exit }' "$TMP/SHA256SUMS")
	if [ -z "$asset" ]; then
		warn "release $1 has no .apk package for $arch; falling back to the standalone archive"
		return 1
	fi
	info "Installing $APP $1 ($asset) from $REPO"
	fetch "$2/$asset" "$TMP/$asset" || die "download failed: $2/$asset"
	verify_sha256 "$TMP/$asset" "$asset"
	if [ ! -f "$CONF" ] && [ -f "$CONF_DIR/homed-ble.conf" ]; then
		mkdir -p "$CONF_DIR"
		cp -p "$CONF_DIR/homed-ble.conf" "$CONF"
	fi
	service_stop_legacy
	# Release packages are not signed with an OpenWrt key.
	apk add --allow-untrusted "$TMP/$asset"
	"$INIT" enable
	[ "$START" = 1 ] || "$INIT" stop 2>/dev/null || true
	info "Configuration: $CONF (kept on updates; a newer default goes to $CONF.apk-new)"
	info "Service: procd ($INIT); logs: logread -f -e $APP"
	info "Done."
}

# Keep the service definitions in sync with packaging/systemd and packaging/openwrt.
write_systemd_unit() {
	cat >"$UNIT" <<EOF
[Unit]
Description=HOMEd BT service (homed-bt)
Documentation=https://github.com/$REPO
After=network-online.target bluetooth.target
Wants=network-online.target

[Service]
Type=simple
# Raw HCI access needs root (or CAP_NET_RAW and CAP_NET_ADMIN).
ExecStart=$BIN -config $CONF
Restart=always
RestartSec=5
SyslogIdentifier=$APP

[Install]
WantedBy=multi-user.target
EOF
	chmod 644 "$UNIT"
}

write_procd_init() {
	cat >"$INIT" <<'EOF'
#!/bin/sh /etc/rc.common
# HOMEd BT service (homed-bt), procd init script.
# START=88 like the other HOMEd services (after mosquitto, S80); the service
# also reconnects to the broker on its own.

START=88
STOP=10

USE_PROCD=1
NAME=homed-bt
PROG=/usr/bin/homed-bt
CONFIG=/etc/homed/homed-bt.conf

start_service() {
	procd_open_instance
	procd_set_param command "$PROG" -config "$CONFIG"
	procd_set_param file "$CONFIG"
	procd_set_param respawn "${respawn_threshold:-3600}" "${respawn_timeout:-5}" "${respawn_retry:-5}"
	procd_set_param stdout 1
	procd_set_param stderr 1
	procd_close_instance
}

# homed-bt reads its config only at start, so reload is a restart.
reload_service() {
	stop
	start
}
EOF
	chmod 755 "$INIT"
}

remove_plugin() {
	rm -f "$WEB_DIR/plugin/js/bt.js" "$WEB_DIR/plugin/js/ble.js"
	rm -rf "$WEB_DIR/plugin/html/bt" "$WEB_DIR/plugin/html/ble"
	for d in "$WEB_DIR/plugin/html" "$WEB_DIR/plugin/js" "$WEB_DIR/plugin"; do
		rmdir "$d" 2>/dev/null || true
	done
}

remove_legacy_plugin() {
	rm -f "$WEB_DIR/plugin/js/ble.js"
	rm -rf "$WEB_DIR/plugin/html/ble"
}

do_install() {
	pkg=$(package_installed)
	if [ -n "$pkg" ] && [ "$pkg" != apk ] && [ "$FORCE" != 1 ]; then
		die "$APP is installed as a package ($pkg); update it with the package manager or use --force"
	fi

	TMP=$(mktemp -d)
	tag=$(resolve_version)
	if use_apk; then
		if install_apk "$tag" "https://github.com/$REPO/releases/download/$tag"; then
			return
		fi
	fi
	arch=$(detect_arch)
	asset="homed-bt-linux-$arch.tar.gz"
	base="https://github.com/$REPO/releases/download/$tag"
	info "Installing $APP $tag ($arch) from $REPO"

	fetch "$base/$asset" "$TMP/$asset" || die "download failed: $base/$asset"
	if fetch "$base/SHA256SUMS" "$TMP/SHA256SUMS" 2>/dev/null; then
		verify_sha256 "$TMP/$asset" "$asset"
	else
		warn "the release has no SHA256SUMS, the download is not verified"
	fi

	mkdir -p "$TMP/x"
	tar -xzf "$TMP/$asset" -C "$TMP/x"
	[ -f "$TMP/x/$APP" ] || die "$asset does not contain $APP"

	# The release archive contains homed-bt.conf. Older or externally built
	# archives may omit it; fall back to the standalone file published with the
	# release assets so first-time installs still receive a usable default.
	if [ ! -f "$TMP/x/$APP.conf" ]; then
		fetch "$base/$APP.conf" "$TMP/x/$APP.conf" 2>/dev/null ||
			die "$asset does not contain $APP.conf and release $tag has no standalone $APP.conf"
	fi

	service_stop_legacy
	service_stop
	cp "$TMP/x/$APP" "$BIN.new"
	chmod 755 "$BIN.new"
	mv -f "$BIN.new" "$BIN"
	info "Binary: $BIN ($("$BIN" -version 2>/dev/null || echo "version unknown"))"

	mkdir -p "$CONF_DIR"
	if [ -f "$CONF" ]; then
		info "Configuration: $CONF (kept)"
	else
		if [ -f "$CONF_DIR/homed-ble.conf" ]; then
			cp -p "$CONF_DIR/homed-ble.conf" "$CONF"
			info "Configuration: migrated $CONF_DIR/homed-ble.conf to $CONF"
		else
			cp "$TMP/x/$APP.conf" "$CONF"
			chmod 600 "$CONF"
			info "Configuration: $CONF (new, edit the MQTT settings)"
		fi
	fi

	if [ -d "$WEB_DIR" ] && [ -d "$TMP/x/homed-web/plugin" ]; then
		mkdir -p "$WEB_DIR/plugin"
		remove_legacy_plugin
		cp -R "$TMP/x/homed-web/plugin/." "$WEB_DIR/plugin/"
		info "homed-web plugin: $WEB_DIR/plugin (needs homed-web with plugin support, see README)"
	else
		info "homed-web plugin: skipped ($WEB_DIR not found)"
	fi

	case "$INIT_SYSTEM" in
	systemd)
		write_systemd_unit
		systemctl daemon-reload
		systemctl enable "$APP" >/dev/null 2>&1
		[ "$START" = 0 ] || systemctl restart "$APP"
		info "Service: systemd ($UNIT); logs: journalctl -u $APP -f"
		;;
	procd)
		write_procd_init
		"$INIT" enable
		[ "$START" = 0 ] || "$INIT" start
		info "Service: procd ($INIT); logs: logread -f -e $APP"
		;;
	*)
		warn "no systemd or procd found; start it yourself: $BIN -config $CONF"
		;;
	esac
	info "Done."
}

do_uninstall() {
	pkg=$(package_installed)
	if [ "$pkg" = apk ]; then
		info "Removing $APP (apk del)"
		apk del "$APP"
		if [ "$PURGE" = 1 ]; then
			rm -f "$CONF" "$CONF.apk-new"
			info "Removed $CONF"
		elif [ -f "$CONF" ]; then
			info "Kept $CONF (use --purge to remove it)"
		fi
		info "Done."
		return
	fi
	if [ -n "$pkg" ] && [ "$FORCE" != 1 ]; then
		die "$APP is installed as a package ($pkg); remove it with the package manager"
	fi
	info "Removing $APP"
	case "$INIT_SYSTEM" in
	systemd)
		systemctl disable --now "$APP" 2>/dev/null || true
		rm -f "$UNIT"
		systemctl daemon-reload
		;;
	procd)
		if [ -x "$INIT" ]; then
			"$INIT" stop 2>/dev/null || true
			"$INIT" disable 2>/dev/null || true
		fi
		rm -f "$INIT"
		;;
	esac
	rm -f "$BIN"
	remove_plugin
	if [ "$PURGE" = 1 ]; then
		rm -f "$CONF"
		info "Removed $CONF"
	elif [ -f "$CONF" ]; then
		info "Kept $CONF (use --purge to remove it)"
	fi
	info "Done."
}

case "$ACTION" in
install) do_install ;;
uninstall) do_uninstall ;;
esac
