#!/bin/sh
# Build OpenWrt .ipk/.apk and Debian .deb packages of homed-ble for one build target.
#
#   scripts/package.sh <artifact-suffix> <binary> <version> <out-dir>
#
#   artifact-suffix  linux-amd64, linux-arm64, linux-armv7, linux-mips or linux-mipsle
#                    (other targets have no packages and are skipped)
#   binary           the cross-compiled homed-ble binary
#   version          package version, must start with a digit (e.g. 2.1.0 or
#                    2.0.0+nightly20261209.1530.abc1234)
#   out-dir          where homed-ble_<version>_<arch>.{ipk,apk,deb} are written
#
# The packages hold the same binary; one .ipk and one .apk are written for every
# OpenWrt architecture name the binary runs on (opkg and apk only install
# packages whose arch matches `opkg print-architecture` / /etc/apk/arch).
# Run from the repository root; needs Go (tools/mkpkg). The .apk packages
# (OpenWrt 25.12+, apk-tools v3) are built with `apk mkpkg` when $APK points to
# an apk-tools 3.x binary (e.g. apk.static from Alpine's apk-tools-static);
# without $APK they are skipped.
set -eu

if [ "$#" -ne 4 ]; then
	sed -n '2,15p' "$0" >&2
	exit 2
fi
SUFFIX=$1
BINARY=$2
VERSION=$3
OUT=$4

# opkg architectures per Go target. GOARM=7 needs a VFP unit (all of these have
# one); mips/mipsle are built with GOMIPS=softfloat and run on any MIPS32 core.
case "$SUFFIX" in
linux-amd64)
	IPK_ARCHS="x86_64"
	DEB_ARCH="amd64"
	;;
linux-arm64)
	IPK_ARCHS="aarch64_generic aarch64_cortex-a53 aarch64_cortex-a72 aarch64_cortex-a76"
	DEB_ARCH="arm64"
	;;
linux-armv7)
	IPK_ARCHS="arm_cortex-a7_neon-vfpv4 arm_cortex-a7_vfpv4 arm_cortex-a9_neon arm_cortex-a9_vfpv3-d16 arm_cortex-a15_neon-vfpv4 arm_cortex-a5_vfpv4 arm_cortex-a8_vfpv3"
	DEB_ARCH="armhf"
	;;
linux-mips)
	IPK_ARCHS="mips_24kc mips_mips32"
	DEB_ARCH=""
	;;
linux-mipsle)
	IPK_ARCHS="mipsel_24kc mipsel_74kc mipsel_mips32"
	DEB_ARCH=""
	;;
*)
	echo "package.sh: no packages for $SUFFIX, skipping" >&2
	exit 0
	;;
esac

NAME=homed-ble
CONF=/etc/homed/homed-ble.conf
DESC="BLE to MQTT bridge for HOMEd (ble2homed): local HCI adapter and ESPHome Bluetooth proxies"
HOMEPAGE="https://github.com/avaksru/ble2homed"
# Static Go binary: only libc/procd from the base system; no homed-qt.
IPK_DEPENDS="libc"

ROOT=$(pwd)
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT INT TERM
mkdir -p "$OUT"

# stage <dir>: files common to both formats.
stage() {
	mkdir -p "$1/usr/bin" "$1/etc/homed" "$1/usr/share/homed-web"
	cp "$BINARY" "$1/usr/bin/$NAME"
	chmod 755 "$1/usr/bin/$NAME"
	cp "$ROOT/configs/homed-ble.conf" "$1$CONF"
	# The config holds the MQTT password: root only (as install.sh does).
	chmod 600 "$1$CONF"
	cp -R "$ROOT/homed-web/plugin" "$1/usr/share/homed-web/"
}

# stage_luci <dir>: LuCI page "HOMEd -> BLE" (OpenWrt only), shipped inside the
# package like the other HOMEd services do.
stage_luci() {
	mkdir -p "$1/usr/share/luci/menu.d" "$1/usr/share/rpcd/acl.d" "$1/www/luci-static/resources/view/homed"
	install -m 644 "$ROOT/packaging/luci/luci-app-homed-ble.menu.json" "$1/usr/share/luci/menu.d/luci-app-homed-ble.json"
	install -m 644 "$ROOT/packaging/luci/luci-app-homed-ble.acl.json" "$1/usr/share/rpcd/acl.d/luci-app-homed-ble.json"
	install -m 644 "$ROOT/packaging/luci/ble.js" "$1/www/luci-static/resources/view/homed/ble.js"
}

(cd "$ROOT" && go build -o "$TMP/mkpkg" ./tools/mkpkg)

stage "$TMP/ipk"
stage_luci "$TMP/ipk"
mkdir -p "$TMP/ipk/etc/init.d"
cp "$ROOT/packaging/openwrt/homed-ble.init" "$TMP/ipk/etc/init.d/$NAME"
chmod 755 "$TMP/ipk/etc/init.d/$NAME"
for arch in $IPK_ARCHS; do
	"$TMP/mkpkg" -format ipk -root "$TMP/ipk" -scripts "$ROOT/packaging/openwrt" \
		-name "$NAME" -version "$VERSION" -arch "$arch" -conffiles "$CONF" -private "$CONF" \
		-description "$DESC" -homepage "$HOMEPAGE" -depends "$IPK_DEPENDS" \
		-out "$OUT/${NAME}_${VERSION}_${arch}.ipk"
	echo "$OUT/${NAME}_${VERSION}_${arch}.ipk"
done

# apk version: no '+' allowed; 2.0.0+nightly202612091530.abc1234 becomes
# 2.0.0_git202612091530 (a post-release suffix, sorts after 2.0.0 and before
# 2.0.1), 2.1.0-rc1 becomes 2.1.0_rc1.
apk_version() {
	printf '%s\n' "$1" | sed -e 's/+[a-z]*\([0-9]*\).*$/_git\1/' -e 's/-\(alpha\|beta\|rc\|pre\)/_\1/'
}

if [ -n "${APK:-}" ]; then
	AVERSION=$(apk_version "$VERSION")
	# OpenWrt keeps the conffile list here (sysupgrade, apk-new handling).
	mkdir -p "$TMP/ipk/lib/apk/packages"
	echo "$CONF" > "$TMP/ipk/lib/apk/packages/$NAME.conffiles"
	for arch in $IPK_ARCHS; do
		"$APK" mkpkg --files "$TMP/ipk" \
			--info "name:$NAME" --info "version:$AVERSION" --info "arch:$arch" \
			--info "description:$DESC" --info "url:$HOMEPAGE" --info "origin:$NAME" --info "depends:libc" \
			--script "post-install:$ROOT/packaging/openwrt/postinst" \
			--script "post-upgrade:$ROOT/packaging/openwrt/postinst" \
			--script "pre-deinstall:$ROOT/packaging/openwrt/prerm" \
			--script "post-deinstall:$ROOT/packaging/openwrt/postrm" \
			--output "$OUT/${NAME}_${AVERSION}_${arch}.apk"
		echo "$OUT/${NAME}_${AVERSION}_${arch}.apk"
	done
else
	echo "package.sh: \$APK not set, skipping .apk packages" >&2
fi

if [ -n "$DEB_ARCH" ]; then
	stage "$TMP/deb"
	mkdir -p "$TMP/deb/lib/systemd/system"
	cp "$ROOT/packaging/systemd/homed-ble.service" "$TMP/deb/lib/systemd/system/"
	chmod 644 "$TMP/deb/lib/systemd/system/homed-ble.service"
	"$TMP/mkpkg" -format deb -root "$TMP/deb" -scripts "$ROOT/packaging/debian" \
		-name "$NAME" -version "$VERSION" -arch "$DEB_ARCH" -conffiles "$CONF" -private "$CONF" \
		-description "$DESC" -homepage "$HOMEPAGE" \
		-out "$OUT/${NAME}_${VERSION}_${DEB_ARCH}.deb"
	echo "$OUT/${NAME}_${VERSION}_${DEB_ARCH}.deb"
fi
