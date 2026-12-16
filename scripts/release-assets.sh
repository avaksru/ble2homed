#!/bin/sh
# Collect the CI build artifacts into one release directory.
#
#   scripts/release-assets.sh <artifacts-dir> <out-dir>
#
# Copies every *.tar.gz, *.ipk, *.apk and *.deb from <artifacts-dir> (any depth) and
# configs/homed-ble.conf and install.sh to <out-dir>, writes <out-dir>/SHA256SUMS
# and prints Markdown tables to stdout: binary and archive sizes (from the
# size-*.txt files of the build jobs) and the packages by family.
set -eu

if [ "$#" -ne 2 ]; then
	sed -n '2,10p' "$0" >&2
	exit 2
fi
IN=$1
OUT=$2
mkdir -p "$OUT"

find "$IN" -type f \( -name '*.tar.gz' -o -name '*.ipk' -o -name '*.apk' -o -name '*.deb' \) -exec cp {} "$OUT/" \;
cp configs/homed-ble.conf install.sh "$OUT/"

(
	cd "$OUT"
	rm -f SHA256SUMS
	# Every file except SHA256SUMS itself, sorted for a stable order.
	find . -maxdepth 1 -type f ! -name SHA256SUMS | sed 's|^\./||' | LC_ALL=C sort |
		while IFS= read -r f; do sha256sum "$f"; done > SHA256SUMS.tmp
	mv SHA256SUMS.tmp SHA256SUMS
)

echo "| Target | Binary | Archive (.tar.gz) |"
echo "|---|---:|---:|"
find "$IN" -type f -name 'size-*.txt' -exec cat {} + | LC_ALL=C sort |
	awk -F'|' '{ printf "| %s | %.1f MiB | %.1f MiB |\n", $1, $2 / 1048576, $3 / 1048576 }'

# Packages: one row per family. The files of a family hold the same binary and
# differ only in the architecture field, so the size is the largest of them.
# Name: homed-ble_<version>_<arch>.<ext>; the version may contain '_' (apk), so
# the arch starts at the first '_'-field that is a family name.
echo
echo "| Packages | Architectures | Example | Size |"
echo "|---|---|---|---:|"
(cd "$OUT" && ls -l -- *.ipk *.apk *.deb 2>/dev/null) | awk '
function mib(b) { return sprintf("%.1f MiB", b / 1048576) }
{
	size = $5; name = $NF
	ext = name; sub(/.*\./, "", ext)
	base = name; sub(/\.[a-z]+$/, "", base); gsub(/x86_64/, "x86-64", base)
	n = split(base, f, "_")
	if (ext == "deb") { fam = "deb"; arch = f[n] }
	else {
		fam = ""
		for (i = 3; i <= n; i++)
			if (f[i] ~ /^(aarch64|arm|mipsel|mips|x86-64)$/) { fam = f[i]; break }
		if (fam == "") next
		arch = f[i]; for (j = i + 1; j <= n; j++) arch = arch "_" f[j]
		sub(/^x86-64/, "x86_64", arch); sub(/^x86-64$/, "x86_64", fam)
	}
	key = fam SUBSEP ext
	if (!(key in cnt) || size > sz[key]) sz[key] = size
	if (!((key, arch) in seen)) { seen[key, arch] = 1; archs[key] = archs[key] (cnt[key]++ ? ", " : "") "`" arch "`" }
	if (!(key in ex)) ex[key] = name
}
END {
	nf = split("aarch64 arm mipsel mips x86_64", fams, " ")
	for (k = 1; k <= nf; k++) {
		fm = fams[k]; ki = fm SUBSEP "ipk"; ka = fm SUBSEP "apk"
		if (!(ki in cnt) && !(ka in cnt)) continue
		a = (ki in cnt) ? archs[ki] : archs[ka]
		e = (ki in cnt) ? "`" ex[ki] "`" : "`" ex[ka] "`"
		s = ""
		if (ki in cnt) s = "ipk " mib(sz[ki])
		if (ka in cnt) s = s (s == "" ? "" : ", ") "apk " mib(sz[ka])
		t = (ki in cnt) ? ".ipk" : ""
		if (ka in cnt) t = t (t == "" ? "" : " / ") ".apk"
		printf "| OpenWrt %s (%s) | %s | %s | %s |\n", fm, t, a, e, s
	}
	kd = "deb" SUBSEP "deb"
	if (kd in cnt) printf "| Debian/Ubuntu (.deb) | %s | `%s` | %s |\n", archs[kd], ex[kd], mib(sz[kd])
}'
