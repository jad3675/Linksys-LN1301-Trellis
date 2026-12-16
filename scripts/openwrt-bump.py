#!/usr/bin/env python3
"""Find a newer OpenWrt point release of the series in openwrt/release.

A release counts only once downloads.openwrt.org has, for TARGET, the
ImageBuilder, the SDK and an MX4300 sysupgrade image (the device is still
built in that release). Release candidates are ignored, and so are new
series (25.12 -> 26.x): those are ports, not bumps.

With nothing newer, prints nothing. Otherwise it rewrites openwrt/release
and the README lines naming the version the build uses, and prints
"old=X" and "new=Y" (GitHub Actions step outputs).

    scripts/openwrt-bump.py [--dry-run] [--index FILE] [--sums DIR]

--index and --sums read saved copies instead of the network, for tests.
"""
import argparse, os, re, sys, urllib.request

BASE = 'https://downloads.openwrt.org/releases/'
TARGET = 'qualcommax/ipq807x'
PROFILE = 'linksys_mx4300'
ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def fetch(url):
    with urllib.request.urlopen(url, timeout=60) as r:
        return r.read().decode()


def versions(index_html):
    """Stable X.Y.Z releases listed in the index, as tuples."""
    out = set()
    for m in re.finditer(r'href="(\d+)\.(\d+)\.(\d+)/"', index_html):
        out.add(tuple(int(x) for x in m.groups()))
    return sorted(out)


def usable(sums, v):
    """The release has what the build needs for this device."""
    need = [rf'\*?openwrt-imagebuilder-{re.escape(v)}-{TARGET.replace("/", "-")}\.Linux-x86_64\.tar\.zst$',
            rf'\*?openwrt-sdk-{re.escape(v)}-{TARGET.replace("/", "-")}_.*\.tar\.zst$',
            rf'\*?openwrt-{re.escape(v)}-{TARGET.replace("/", "-")}-{PROFILE}-squashfs-sysupgrade\.bin$']
    names = [l.split()[-1] for l in sums.splitlines() if l.strip()]
    return all(any(re.search(n, name) for name in names) for n in need)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--dry-run', action='store_true')
    ap.add_argument('--index')
    ap.add_argument('--sums')
    a = ap.parse_args()

    path = os.path.join(ROOT, 'openwrt', 'release')
    cur_s = open(path).read().strip()
    cur = tuple(int(x) for x in cur_s.split('.'))
    index = open(a.index).read() if a.index else fetch(BASE)
    newer = [v for v in versions(index) if v[:2] == cur[:2] and v > cur]
    for v in sorted(newer, reverse=True):
        vs = '.'.join(map(str, v))
        if a.sums:
            p = os.path.join(a.sums, vs)
            sums = open(p).read() if os.path.exists(p) else ''
        else:
            try:
                sums = fetch(f'{BASE}{vs}/targets/{TARGET}/sha256sums')
            except Exception as e:
                print(f'{vs}: no sha256sums for {TARGET} yet ({e})', file=sys.stderr)
                continue
        if not usable(sums, vs):
            print(f'{vs}: listed, but the ImageBuilder, SDK or {PROFILE} image is not there yet', file=sys.stderr)
            continue
        if not a.dry_run:
            open(path, 'w').write(vs + '\n')
            readme = os.path.join(ROOT, 'README.md')
            r = open(readme).read()
            # Only the lines that describe the current build; statements
            # about what was tested on a given version stay as written.
            r = r.replace(f'openwrt-{cur_s}-trellis', f'openwrt-{vs}-trellis')
            r = r.replace(f'build downloads the OpenWrt {cur_s}', f'build downloads the OpenWrt {vs}')
            open(readme, 'w').write(r)
        print(f'old={cur_s}')
        print(f'new={vs}')
        return
    print(f'{cur_s} is the newest usable {cur[0]}.{cur[1]}.x', file=sys.stderr)


if __name__ == '__main__':
    main()
