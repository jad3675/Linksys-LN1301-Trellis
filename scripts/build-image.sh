#!/usr/bin/env bash
# Build the Trellis package with the OpenWrt SDK, then a flashable image with
# the OpenWrt ImageBuilder.
#
#   scripts/build-image.sh [profile ...]
#
# Environment:
#   RELEASE   OpenWrt release (default: the version in openwrt/release)
#   TARGET    target/subtarget (default qualcommax/ipq807x)
#   WORKDIR   where SDK and ImageBuilder are unpacked
#             (default ~/.cache/trellis-build; must be outside this repo)
#   OUTDIR    where images are copied (default ./dist)
#   JOBS      parallel make jobs (default nproc)
#
# Requires: curl, zstd, tar, make, gcc, g++, git, rsync, gawk, perl, python3,
# and a Go >= 1.24.6 toolchain on PATH (used only to bootstrap the SDK's Go).
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
# One place names the OpenWrt release; .github/workflows/openwrt-bump.yml
# opens a pull request when a newer point release of the series appears.
RELEASE=${RELEASE:-$(tr -d '[:space:]' < "$ROOT/openwrt/release")}
TARGET=${TARGET:-qualcommax/ipq807x}
PROFILES=("${@:-linksys_mx4300}")
WORKDIR=${WORKDIR:-${XDG_CACHE_HOME:-$HOME/.cache}/trellis-build}
OUTDIR=${OUTDIR:-$ROOT/dist}
JOBS=${JOBS:-$(nproc)}

# The SDK builds Go's bootstrap compilers from source. Inside this repo they
# would find our go.mod, demand a newer toolchain and fail, so the build
# tree must live elsewhere.
mkdir -p "$WORKDIR"
WORKDIR=$(cd "$WORKDIR" && pwd)
case "$WORKDIR/" in
"$ROOT"/*) echo "WORKDIR ($WORKDIR) must be outside the repository" >&2; exit 1 ;;
esac

BASE="https://downloads.openwrt.org/releases/$RELEASE/targets/$TARGET"
mkdir -p "$WORKDIR" "$OUTDIR"
cd "$WORKDIR"

log() { printf '\n==> %s\n' "$*"; }

log "Fetching checksums for OpenWrt $RELEASE $TARGET"
curl -fsSL -o sha256sums "$BASE/sha256sums"

fetch() { # pattern
	local name
	name=$(grep -oE "[^ *]*$1[^ ]*\.tar\.zst" sha256sums | head -n1)
	[ -n "$name" ] || { echo "no $1 in sha256sums" >&2; exit 1; }
	if [ ! -f "$name" ] || ! grep " \*\?$name\$" sha256sums | sha256sum -c --status; then
		log "Downloading $name"
		curl -fL -o "$name" "$BASE/$name"
	fi
	grep " \*\?$name\$" sha256sums | sha256sum -c --quiet
	local dir=${name%.tar.zst}
	if [ ! -d "$dir" ]; then
		log "Unpacking $name"
		tar --zstd -xf "$name"
	fi
	echo "$WORKDIR/$dir"
}

SDK=$(fetch "openwrt-sdk-" | tail -n1)
IB=$(fetch "openwrt-imagebuilder-" | tail -n1)

log "Preparing SDK feeds (pinned to the release)"
cd "$SDK"
# Only the packages feed is needed, for the Go toolchain. Runtime
# dependencies (batman-adv, wpad, iw) come from the release repositories at
# image build time; see EXTRA_DEPENDS in openwrt/trellis/Makefile.
grep -E '^src-git packages ' feeds.conf.default > feeds.conf
./scripts/feeds update -a
./scripts/feeds install golang
ln -sfn "$ROOT/openwrt/trellis" package/trellis

if [ ! -f .config ] || ! grep -q '^CONFIG_PACKAGE_trellis=m' .config; then
	make defconfig >/dev/null
	cat >> .config <<-EOF
	CONFIG_PACKAGE_trellis=m
	# CONFIG_ALL is not set
	# CONFIG_ALL_NONSHARED is not set
	# CONFIG_ALL_KMODS is not set
	EOF
fi
GOROOT_HOST=$(go env GOROOT)
sed -i '/^CONFIG_GOLANG_EXTERNAL_BOOTSTRAP_ROOT=/d' .config
echo "CONFIG_GOLANG_EXTERNAL_BOOTSTRAP_ROOT=\"$GOROOT_HOST\"" >> .config
make defconfig >/dev/null

log "Compiling trellis"
make package/trellis/clean >/dev/null 2>&1 || true
make package/trellis/compile -j"$JOBS" V=s > "$WORKDIR/sdk-build.log" 2>&1 || {
	tail -n 60 "$WORKDIR/sdk-build.log"
	exit 1
}
# Newest trellis package, as an absolute path (we change directory next).
PKG=$(find "$SDK/bin/packages" -name 'trellis-*.apk' -printf '%T@ %p\n' | sort -n | tail -n1 | cut -d' ' -f2-)
[ -n "$PKG" ] || { echo "trellis package not found" >&2; exit 1; }
log "Built $(basename "$PKG")"

log "Building images"
cd "$IB"
# Upstream fix 5f889eaa ("imagebuilder: fix parsing ABI for apk packages"),
# not in every release's ImageBuilder: a package with several apk tags on
# one line (libustream-mbedtls) yields a garbage ABI suffix and the build
# fails with "openwrt:section (no such package)".
sed -i "s/| grep openwrt:abiversion | awk -F= '{print \$\$2; exit}')/| tr ' ' '\\\\n' | grep '^openwrt:abiversion=' | cut -d= -f2 | head -n1)/" Makefile
mkdir -p packages
rm -f packages/trellis-*.apk
cp "$PKG" packages/

# An access point needs none of the router services; Trellis needs the full
# wpad (802.11s + SAE) instead of the basic one.
PACKAGES="trellis kmod-batman-adv batctl-default wpad-mbedtls iw \
	-wpad-basic-mbedtls -dnsmasq -odhcpd-ipv6only -firewall4 -nftables \
	-kmod-nft-offload -ppp -ppp-mod-pppoe"

# Files laid over the root filesystem: OpenWrt's bootcount with the Linksys
# dual-boot branch handed to Trellis (trial boots, see trellis-slot).
FILES_DIR="$ROOT/openwrt/image-files"

for profile in "${PROFILES[@]}"; do
	make image PROFILE="$profile" PACKAGES="$PACKAGES" EXTRA_IMAGE_NAME=trellis FILES="$FILES_DIR" \
		> "$WORKDIR/ib-$profile.log" 2>&1 || {
		tail -n 60 "$WORKDIR/ib-$profile.log"
		exit 1
	}
done

# The overlay must have replaced upstream's script, or trial boots silently
# stop working.
ROOTDIR=$(find "$IB/build_dir" -maxdepth 5 -type f -path '*/root-*/etc/init.d/bootcount' -printf '%h\n' | head -n1 | sed 's,/etc/init.d$,,')
grep -q trellis-slot "$ROOTDIR/etc/init.d/bootcount" || {
	echo "image root has upstream's bootcount, not the Trellis one" >&2
	exit 1
}

log "Marking the images as Trellis builds"
# The node refuses to roll out an image without this marker, so a stock
# OpenWrt image cannot take a node out of the network by accident.
FWTOOL=$(find "$IB/staging_dir/host" -name fwtool -type f -perm -u+x | head -n1)
[ -n "$FWTOOL" ] || { echo "fwtool not found in the ImageBuilder" >&2; exit 1; }
TRELLIS_VERSION=$(basename "$PKG" .apk)
TRELLIS_VERSION=${TRELLIS_VERSION#trellis-}
found=0
while IFS= read -r img; do
	"$ROOT/scripts/stamp-image.sh" "$FWTOOL" "$img" "$TRELLIS_VERSION" "$RELEASE"
	found=1
done < <(find "bin/targets/$TARGET" -maxdepth 1 -type f -name '*trellis*sysupgrade.bin')
[ "$found" = 1 ] || { echo "no sysupgrade image to mark" >&2; exit 1; }

log "Collecting artifacts"
find "bin/targets/$TARGET" -maxdepth 1 -type f -name '*trellis*' \( -name '*.bin' -o -name '*.itb' -o -name '*.manifest' \) \
	-exec cp {} "$OUTDIR/" \;
cp "$PKG" "$OUTDIR/"
(cd "$OUTDIR" && sha256sum -- * > sha256sums)
ls -l "$OUTDIR"
