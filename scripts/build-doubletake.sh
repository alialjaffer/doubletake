#!/bin/bash
# Build doubletake without installing GStreamer -devel packages system-wide.
#
# Why: Fedora ships the GStreamer runtime but not gstreamer1-devel, and
# doubletake needs gstreamer-1.0 / gstreamer-app-1.0 / gstreamer-video-1.0
# headers at build time. This script downloads the -devel RPMs, unpacks them
# into a private sysroot, and points pkg-config/CGO at it.
#
# Usage: build-doubletake.sh [output-path] [build-dir]
#   build-doubletake.sh                 -> ~/bin/doubletake-fork
#   build-doubletake.sh /tmp/dt /tmp/dt-src
set -euo pipefail

# This script is often invoked from a non-login context (sudo, runuser, a
# systemd unit, an agent), where PATH is a bare /usr/bin:/bin and the Go
# toolchain is invisible. Find go before anything depends on it and say so
# clearly, rather than failing later with "go: command not found".
if ! command -v go >/dev/null 2>&1; then
	for candidate in \
		"$HOME/.linuxbrew/bin" \
		/home/linuxbrew/.linuxbrew/bin \
		/usr/local/go/bin \
		"$HOME/.local/bin"; do
		if [ -x "$candidate/go" ]; then
			PATH="$candidate:$PATH"
			export PATH
			break
		fi
	done
fi
if ! command -v go >/dev/null 2>&1; then
	echo "build-doubletake.sh: no 'go' on PATH (looked in PATH, Linuxbrew, /usr/local/go)" >&2
	echo "  run from a login shell, or set PATH to include the Go toolchain" >&2
	exit 1
fi

OUT="${1:-$HOME/bin/doubletake-fork}"
SRC="${2:-$HOME/doubletake}"
SYSROOT="${DT_SYSROOT:-/tmp/dt-gstroot}"

if [ ! -d "$SRC/cmd/doubletake" ]; then
    echo "no source at $SRC (expected a doubletake checkout)" >&2
    exit 1
fi

# Dependencies pulled as RPMs rather than installed. gstreamer1-devel needs
# glib2-devel (already present on Fedora Workstation) and libdrm-devel.
PKGS=(gstreamer1-devel gstreamer1-plugins-base-devel libdrm-devel)

if [ ! -f "$SYSROOT/usr/lib64/pkgconfig/gstreamer-1.0.pc" ]; then
    mkdir -p "$SYSROOT" /tmp/dt-rpms
    # i686 variants are fetched too by dnf; keep only x86_64.
    dnf download --destdir /tmp/dt-rpms "${PKGS[@]}" >/dev/null 2>&1
    for f in /tmp/dt-rpms/*x86_64.rpm; do
        rpm2cpio "$f" | (cd "$SYSROOT" && cpio -idmu --quiet)
    done
    # -devel provides lib*.so symlinks that resolve to the runtime .so.0 files
    # living in /usr/lib64; link those in so the linker can follow them.
    for f in /usr/lib64/libgst*-1.0.so.* /usr/lib64/libdrm*.so.*; do
        [ -e "$f" ] && ln -sf "$f" "$SYSROOT/usr/lib64/$(basename "$f")"
    done
fi

export PKG_CONFIG_PATH="$SYSROOT/usr/lib64/pkgconfig:/usr/lib64/pkgconfig"
export CGO_CFLAGS="-I$SYSROOT/usr/include/gstreamer-1.0 -I$SYSROOT/usr/include/libdrm"
export CGO_LDFLAGS="-L$SYSROOT/usr/lib64"

cd "$SRC"
CGO_ENABLED=1 go build \
    -ldflags="-X doubletake/internal/version.Version=$(git describe --tags --always --dirty 2>/dev/null || echo devel) \
              -X doubletake/internal/version.Commit=$(git rev-parse --short HEAD)" \
    -o "$OUT" ./cmd/doubletake

echo "built: $OUT"
"$OUT" --version
