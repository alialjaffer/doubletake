#!/bin/sh
# Verify that the capture pipeline in this tree produces real frames.
#
# Why this exists: NVENC fills any CBR target with black without reporting an
# error, so a pipeline that merely starts and streams proves nothing. This runs
# the shipped Wayland system-memory capture pipeline (with videotestsrc in place
# of the portal stream), encodes it with NVENC, decodes the bitstream with
# ffmpeg, and asserts BT.709 TV-range luma values:
#
#   white   -> Y 235
#   black   -> Y 16
#   letterbox bars -> Y 16 (a 4:3 source into the 16:9 receiver canvas)
#
# and that the bitstream carries bt709 / tv range colorimetry.
#
# Usage: scripts/verify-capture-frames.sh [go test flags]
#
# Both the system-memory and the GL scaling plans are verified; the GL plan is
# skipped only when one of its GStreamer elements is not installed.
set -eu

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

for tool in gst-launch-1.0 gst-inspect-1.0 ffmpeg ffprobe; do
    command -v "$tool" >/dev/null 2>&1 || {
        printf '%s is required\n' "$tool" >&2
        exit 1
    }
done
if ! gst-inspect-1.0 nvh265enc >/dev/null 2>&1; then
    printf 'nvh265enc (GStreamer nvcodec) is required\n' >&2
    exit 1
fi

DOUBLETAKE_VERIFY_CAPTURE_FRAMES=1 \
    go test ./internal/airplay -count=1 -v \
    -run '^TestCapturePipelineFrameVerification$' \
    -timeout 10m "$@"
