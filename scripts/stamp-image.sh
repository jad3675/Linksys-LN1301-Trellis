#!/usr/bin/env bash
# Mark a sysupgrade image as a Trellis build by adding a "trellis" object to
# its fwtool metadata, the JSON trailer sysupgrade reads to match boards:
#
#   "trellis": { "version": "0.6.0-r1", "openwrt": "25.12.7" }
#
# sysupgrade ignores keys it does not know, so the image installs exactly as
# before. Trellis refuses to roll out an image without the marker.
#
#   scripts/stamp-image.sh FWTOOL IMAGE TRELLIS_VERSION OPENWRT_RELEASE
#
# FWTOOL is the ImageBuilder's host build (staging_dir/host/bin/fwtool).
set -euo pipefail
[ $# -eq 4 ] || { echo "usage: $0 FWTOOL IMAGE TRELLIS_VERSION OPENWRT_RELEASE" >&2; exit 2; }
FWTOOL=$1 IMG=$2 VERSION=$3 OPENWRT=$4

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# A signature, if any, covers the metadata; it goes, since the metadata
# changes. Release images from the ImageBuilder carry none.
if "$FWTOOL" -q -t -s "$tmp/sig" "$IMG"; then
	echo "stamp: removed the image signature (it covered the old metadata)" >&2
fi
"$FWTOOL" -q -t -i "$tmp/meta.json" "$IMG" || { echo "stamp: $IMG has no fwtool metadata" >&2; exit 1; }

python3 - "$tmp/meta.json" "$VERSION" "$OPENWRT" <<'PY'
import json, sys
path, version, openwrt = sys.argv[1:]
meta = json.load(open(path))
meta["trellis"] = {"version": version, "openwrt": openwrt}
open(path, "w").write(json.dumps(meta, separators=(", ", ": ")))
PY

"$FWTOOL" -q -I "$tmp/meta.json" "$IMG"

# Read it back the way a node will.
"$FWTOOL" -q -i "$tmp/check.json" "$IMG"
python3 - "$tmp/check.json" "$VERSION" <<'PY'
import json, sys
m = json.load(open(sys.argv[1]))
assert m.get("trellis", {}).get("version") == sys.argv[2], m
assert m.get("supported_devices"), m
PY
echo "stamp: $(basename "$IMG") marked as Trellis $VERSION on OpenWrt $OPENWRT" >&2
