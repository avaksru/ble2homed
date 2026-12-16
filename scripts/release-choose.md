**Which file?**
- OpenWrt up to 24.10 (opkg): the `.ipk` whose architecture is listed by `opkg print-architecture`.
- OpenWrt 25.12+ (apk): the `.apk` matching `cat /etc/apk/arch`.
- Debian/Ubuntu: the `.deb` for `dpkg --print-architecture` (`apt install ./homed-ble_*.deb`).
- Anything else: `install.sh` (picks the archive itself) or the `.tar.gz` for your CPU.

In the packages table, the files of one family hold the same binary and differ only in the architecture field.
