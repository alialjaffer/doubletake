#!/bin/sh
# Build and install the io.mpv.Mpv trampoline Flatpak.
#
# Why this exists: Stremio's streaming server resolves its "MPV" external
# player on Linux by looking for a Flatpak app with id "io.mpv.Mpv" (note the
# lowercase v - the real Flatpak is io.mpv.MPV, so this slot is permanently
# free). When it finds that directory it lists MPV as a play-on-device option
# and launches `flatpak run io.mpv.Mpv <args>`. This app's only job is to
# trampoline that invocation to the host's dt-cast, which casts to the TV via
# doubletake instead of opening a local player window.
#
# Requires: flatpak, ostree, org.freedesktop.Platform//25.08 and
# org.freedesktop.Sdk//25.08 (both pulled in by most desktop installs).
set -eu

cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

app_id=io.mpv.Mpv
runtime=org.freedesktop.Platform
sdk=org.freedesktop.Sdk
branch=25.08

flatpak build-init "$work/build" "$app_id" "$sdk" "$runtime" "$branch" >/dev/null
mkdir -p "$work/build/files/bin" "$work/build/files/share/applications"
install -m755 mpv "$work/build/files/bin/mpv"
install -m644 io.mpv.Mpv.desktop "$work/build/files/share/applications/io.mpv.Mpv.desktop"
flatpak build-finish --command=mpv --talk-name=org.freedesktop.Flatpak \
    --share=network "$work/build" >/dev/null

ostree init --repo="$work/repo" --mode=archive >/dev/null 2>&1
flatpak build-export "$work/repo" "$work/build" >/dev/null
flatpak build-bundle "$work/repo" "$work/$app_id.flatpak" "$app_id" >/dev/null

flatpak install --user -y --reinstall "$work/$app_id.flatpak" >/dev/null

# Stremio's server.js discovers players by existence of the app directory
# under two fixed roots. Modern user installs land in share/, which it does
# not check - link the legacy path it does check.
mkdir -p "$HOME/.local/var/flatpak/app"
ln -sfn "$HOME/.local/share/flatpak/app/$app_id" "$HOME/.local/var/flatpak/app/$app_id"

# A just-installed app has no document-portal directory until the portal
# rescans; create it so the first `flatpak run` does not fail in bwrap.
mkdir -p "${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/doc/by-app/$app_id"

echo "installed $app_id; pick MPV as the external player in Stremio and it will cast via dt-cast"
echo "smoke test: flatpak run $app_id --version"
