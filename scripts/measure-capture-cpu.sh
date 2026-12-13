#!/bin/sh
# Measure the CPU cost of the shipped capture pipeline against the stage order it
# replaced, at the receiver canvas (3840x2160@30) with a live synthetic source of
# the desktop size (2560x1440 packed BGRx, i.e. what the portal delivers).
#
# Both pipelines are built in this tree, so the before/after comparison stays
# reproducible: internal/airplay/capture_cpu_test.go keeps the pre-change stage
# order as an explicit baseline.
#
# Usage: scripts/measure-capture-cpu.sh [--gl] [go test flags]
#
#   --gl  also measure the opt-in GL scaling plan (DOUBLETAKE_GL_CAPTURE=1)
set -eu

gl_capture=
while [ $# -gt 0 ]; do
    case $1 in
    --gl) gl_capture=1; shift ;;
    --) shift; break ;;
    *) break ;;
    esac
done

cd "$(dirname "$0")/.."

sysroot=${DT_SYSROOT:-/tmp/dt-gstroot}
if [ -f "$sysroot/usr/lib64/pkgconfig/gstreamer-1.0.pc" ]; then
    PKG_CONFIG_PATH="$sysroot/usr/lib64/pkgconfig:/usr/lib64/pkgconfig"
    CGO_CFLAGS="-I$sysroot/usr/include/gstreamer-1.0 -I$sysroot/usr/include/libdrm"
    CGO_LDFLAGS="-L$sysroot/usr/lib64"
    export PKG_CONFIG_PATH CGO_CFLAGS CGO_LDFLAGS
else
    printf 'missing GStreamer headers in %s\n' "$sysroot" >&2
    printf 'build once with ~/bin/build-doubletake.sh to populate it\n' >&2
    exit 1
fi

command -v gst-launch-1.0 >/dev/null 2>&1 || {
    printf 'gst-launch-1.0 is required\n' >&2
    exit 1
}

# Each variant is measured for 20s of live video; allow for both plus build time.
DOUBLETAKE_MEASURE_CAPTURE_CPU=1 \
    DOUBLETAKE_GL_CAPTURE="${gl_capture:-0}" \
    go test ./internal/airplay -count=1 -v \
    -run '^TestCapturePipelineCPUBudget$' \
    -timeout 10m "$@"
