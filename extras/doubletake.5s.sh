#!/bin/bash
# doubletake SwiftBar plugin - menu bar control for the doubletake daemon.
#
# macOS equivalent of the GNOME Shell indicator in gnome-extension/: same
# daemon socket protocol, same feature set (devices, connect/disconnect,
# credential entry, mute, per-device volume steppers, cast-from-clipboard,
# scan, debug logging), driven entirely through `doubletake ctl`.
#
# Install: copy/symlink this file into SwiftBar's plugin directory as
# "doubletake.5s.sh" (the suffix is SwiftBar's refresh interval).
# SwiftBar itself: brew install --cask swiftbar
#
# <swiftbar.hideAbout>true</swiftbar.hideAbout>
# <swiftbar.hideRunInTerminal>true</swiftbar.hideRunInTerminal>
# <swiftbar.hideLastUpdated>true</swiftbar.hideLastUpdated>
# <swiftbar.hideDisabledPlugins>true</swiftbar.hideDisabledPlugins>

export PATH="$HOME/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

BIN="${DOUBLETAKE_BIN:-}"
if [ -z "$BIN" ]; then
	if command -v doubletake >/dev/null 2>&1; then
		BIN=$(command -v doubletake)
	elif [ -x "$HOME/doubletake/bin/native/darwin-arm64/doubletake" ]; then
		BIN="$HOME/doubletake/bin/native/darwin-arm64/doubletake"
	else
		BIN=doubletake
	fi
fi
CAST="${DOUBLETAKE_CAST:-}"
if [ -z "$CAST" ]; then
	if command -v doubletake-cast >/dev/null 2>&1; then
		CAST=$(command -v doubletake-cast)
	elif [ -x "$HOME/.local/bin/doubletake-cast" ]; then
		CAST="$HOME/.local/bin/doubletake-cast"
	else
		CAST=doubletake-cast
	fi
fi

STATE_DIR="${XDG_STATE_HOME:-$HOME/.local/state}/doubletake"
LOG_FILE="$STATE_DIR/systray.log"
DEBUG_FLAG="$STATE_DIR/systray.debug"

log_line() {
	# $1 message, $2 verbose(1/0)
	if [ "${2:-0}" = 1 ] && [ ! -f "$DEBUG_FLAG" ]; then
		return 0
	fi
	mkdir -p "$STATE_DIR" 2>/dev/null || return 0
	if [ -f "$LOG_FILE" ] && [ "$(stat -f%z "$LOG_FILE" 2>/dev/null || echo 0)" -gt 262144 ] 2>/dev/null; then
		tail -n 2000 "$LOG_FILE" >"$LOG_FILE.tmp" 2>/dev/null && mv "$LOG_FILE.tmp" "$LOG_FILE"
	fi
	printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$1" >>"$LOG_FILE" 2>/dev/null || true
}

find_socket() {
	local cand
	for cand in "${DOUBLETAKE_SOCKET:-}" "${XDG_RUNTIME_DIR:-}/doubletake.sock" "${TMPDIR:-/tmp}/doubletake.sock" "/tmp/doubletake.sock"; do
		[ -n "$cand" ] || continue
		[ -S "$cand" ] || continue
		if "$BIN" ctl -socket "$cand" status >/dev/null 2>&1; then
			printf '%s' "$cand"
			return 0
		fi
	done
	return 1
}

SOCK=$(find_socket) || SOCK=""

dt() {
	if [ -n "$SOCK" ]; then
		"$BIN" ctl -socket "$SOCK" "$@"
	else
		"$BIN" ctl "$@"
	fi
}

self_path() {
	# Absolute path of this script for SwiftBar bash actions.
	local p=$0
	case $p in
	/*) printf '%s' "$p" ;;
	*) printf '%s/%s' "$(cd "$(dirname "$p")" 2>/dev/null && pwd)" "$(basename "$p")" ;;
	esac
}

# --- actions (invoked by SwiftBar menu items) ------------------------------

do_action() {
	local action=$1
	case $action in
	connect)
		dt connect "$2" >/dev/null 2>&1 || log_line "connect $2 failed"
		;;
	disconnect)
		dt disconnect "$2" >/dev/null 2>&1 || log_line "disconnect $2 failed"
		;;
	disconnect-all)
		dt disconnect >/dev/null 2>&1 || log_line "disconnect all failed"
		;;
	mute-toggle)
		if dt status 2>/dev/null | grep -q '"audio_muted":true'; then
			dt unmute >/dev/null 2>&1
		else
			dt mute >/dev/null 2>&1
		fi
		;;
	volume)
		# $2 = target IP, $3 = delta db
		local cur new
		cur=$(dt volume "$2" 2>/dev/null | python3 -c 'import json,sys
try: print(json.load(sys.stdin).get("volume_db") or "")
except Exception: pass' 2>/dev/null)
		[ -n "$cur" ] || cur=-20
		new=$(python3 -c "v=float('$cur')+float('$3'); print(max(-30, min(0, v)))")
		dt volume "$2" "$new" >/dev/null 2>&1 || log_line "volume $2 -> $new failed"
		log_line "volume $2 -> $new dB" 1
		;;
	cast)
		"$CAST" --clipboard >/dev/null 2>&1 || log_line "cast from clipboard failed"
		;;
	scan)
		dt discover >/dev/null 2>&1 || log_line "discover failed"
		;;
	pin)
		local ip=$1 text
		text=$(osascript -e "Tell application \"System Events\" to display dialog \"Enter the PIN or password shown on the receiver:\" default answer \"\" with title \"doubletake\"" 2>/dev/null | sed -n 's/.*text returned://p')
		if [ -n "$text" ]; then
			dt connect "$ip" "$text" >/dev/null 2>&1 || log_line "pin submit for $ip failed"
		fi
		;;
	start-daemon)
		nohup "$BIN" -daemonize >/dev/null 2>&1 &
		log_line "started daemon"
		;;
	toggle-debug)
		mkdir -p "$STATE_DIR"
		if [ -f "$DEBUG_FLAG" ]; then
			rm -f "$DEBUG_FLAG"
			log_line "debug logging disabled"
		else
			: >"$DEBUG_FLAG"
			log_line "debug logging enabled" 1
		fi
		;;
	open-log)
		mkdir -p "$STATE_DIR"
		[ -f "$LOG_FILE" ] || : >"$LOG_FILE"
		open "$LOG_FILE" >/dev/null 2>&1
		;;
	esac
}

if [ "${1:-}" = "action" ]; then
	shift
	do_action "$@"
	exit 0
fi

# --- rendering ---------------------------------------------------------------

if [ -z "$SOCK" ]; then
	printf '| sfimage=display.trianglebadge.exclamationmark color=#FF9F0A\n'
	printf 'doubletake daemon not running | color=#FF9F0A\n'
	printf -- '---\n'
	printf 'Start doubletake daemon | bash=%s param1=action param2=start-daemon terminal=false refresh=true\n' "$(self_path)"
	printf -- '---\n'
else
	# One python pass over both JSON documents -> TSV lines:
	#   S <state> ; D <name> <model> <ip> <stream-state|-> <subtitle...> ;
	#   M <any-muted 0/1> <any-audio 0/1> <err>
	STATUS_JSON=$(dt status 2>/dev/null)
	DEVICES_JSON=$(dt devices 2>/dev/null)
	RENDER=$(printf '%s\n%s\n' "$STATUS_JSON" "$DEVICES_JSON" | python3 -c '
import json, sys
raw = sys.stdin.read().splitlines()
def load(line):
    try: return json.loads(line) if line.strip() else {}
    except Exception: return {}
status = load(raw[0] if raw else "")
devices = load(raw[1] if len(raw) > 1 else {})
def clean(v):
    return str(v or "").replace("\t", " ").replace("\n", " ").strip()
streams = {}
for s in status.get("streams") or []:
    ip = s.get("device_ip") or ""
    streams[ip] = s
rows = []
for d in devices.get("devices") or []:
    ip = clean(d.get("ip")); name = clean(d.get("name")); model = clean(d.get("model"))
    st = streams.get(d.get("ip")) or {}
    state = st.get("state") or "-"
    if state == "streaming" or st.get("credential_kind"):
        parts = []
        if st.get("width") and st.get("height"): parts.append("%sx%s" % (st.get("width"), st.get("height")))
        if st.get("codec"): parts.append(str(st["codec"]).upper())
        if st.get("bitrate_kbps"): parts.append("%.1f Mbps" % (st["bitrate_kbps"] / 1000))
        if st.get("audio_only"): parts.append("audio only")
        if st.get("timing_protocol"): parts.append(str(st["timing_protocol"]))
        sub = " · ".join(parts) or state
    elif state in ("connecting", "pin_required"):
        sub = "waiting for password" if st.get("credential_kind") == "password" else ("waiting for PIN" if state == "pin_required" else "connecting…")
    else:
        sub = " · ".join(x for x in (model, ip) if x)
    rows.append((1 if state == "streaming" or state in ("connecting", "pin_required") else 0, ip, name, model, state, sub, "1" if st.get("has_audio") else "0", "1" if st.get("audio_muted") else "0", "1" if st.get("credential_kind") else "0"))
rows.sort(key=lambda r: (not r[0], r[1]))
active = [r for r in rows if r[4] == "streaming"]
any_audio = any(r[6] == "1" for r in active)
all_muted = bool(active) and all(r[7] == "1" for r in active if r[6] == "1")
err = clean(status.get("error"))
print("STATE\t" + clean(status.get("state") or "idle"))
for r in rows:
    print("\t".join(["DEV", r[2], r[3], r[1], r[4], r[5], r[6], r[7], r[8]]))
print("\t".join(["META", "1" if all_muted else "0", "1" if any_audio else "0", err]))
' 2>/dev/null)

	SELF=$(self_path)
	ANY_STREAMING=0
	ANY_AUDIO=0
	ALL_MUTED=0
	HEADER=""
	TMP=$(mktemp)
	printf '%s\n' "$RENDER" >"$TMP"
	if grep -q $'^DEV\t.*\tstreaming\t' "$TMP"; then ANY_STREAMING=1; fi
	# Title
	if [ "$ANY_STREAMING" = 1 ]; then
		printf '| sfimage=airplayvideo color=#0A84FF\n'
	else
		printf '| sfimage=display color=#AAAAAA\n'
	fi
	# Header line
	STATE=$(awk -F '\t' '$1=="STATE"{print $2}' "$TMP")
	case $STATE in
	streaming) HDR="Mirroring" ;;
	connecting|pin_required) HDR="Connecting…" ;;
	discovering) HDR="Discovering…" ;;
	*) HDR="Not mirroring" ;;
	esac
	printf '%s | disabled=true\n' "$HDR"
	# Devices
	while IFS="$(printf '\t')" read -r kind name model ip state sub hasaudio muted cred; do
		[ "$kind" = DEV ] || continue
		if [ "$state" = streaming ]; then
			printf '%s | bash=%s param1=action param2=disconnect param3=%s terminal=false refresh=true sfimage=stop.circle\n' "$name — $sub" "$SELF" "$ip"
		elif [ "$state" = connecting ] || [ "$state" = pin_required ] || [ "$cred" = 1 ]; then
			if [ "$cred" = 1 ]; then
				printf '%s | bash=%s param1=action param2=pin param3=%s terminal=false refresh=true sfimage=key\n' "$name — $sub" "$SELF" "$ip"
			else
				printf '%s — %s | disabled=true sfimage=hourglass\n' "$name" "$sub"
			fi
		else
			printf '%s | bash=%s param1=action param2=connect param3=%s terminal=false refresh=true sfimage=play.circle\n' "$name — $sub" "$SELF" "$ip"
		fi
	done <"$TMP"
	printf -- '---\n'
	# Volume steppers for the first streaming target with audio
	VOL_IP=$(awk -F '\t' '$1=="DEV" && $5=="streaming" && $7=="1"{print $4; exit}' "$TMP")
	if [ -n "$VOL_IP" ]; then
		printf 'Volume +3 dB | bash=%s param1=action param2=volume param3=%s param4=3 terminal=false refresh=true sfimage=volume.2\n' "$SELF" "$VOL_IP"
		printf 'Volume −3 dB | bash=%s param1=action param2=volume param3=%s param4=-3 terminal=false refresh=true sfimage=volume.1\n' "$SELF" "$VOL_IP"
	fi
	# Mute toggle
	META=$(awk -F '\t' '$1=="META"{print $2"\t"$3}' "$TMP")
	ALL_MUTED=$(printf '%s' "$META" | cut -f1)
	ANY_AUDIO=$(printf '%s' "$META" | cut -f2)
	if [ "$ANY_AUDIO" = 1 ]; then
		if [ "$ALL_MUTED" = 1 ]; then
			printf 'Unmute audio | bash=%s param1=action param2=mute-toggle terminal=false refresh=true sfimage=volume.slash\n' "$SELF"
		else
			printf 'Mute audio | bash=%s param1=action param2=mute-toggle terminal=false refresh=true sfimage=volume.2\n' "$SELF"
		fi
	fi
	printf 'Cast media from clipboard | bash=%s param1=action param2=cast terminal=false refresh=true sfimage=doc.on.clipboard\n' "$SELF"
	printf 'Scan for devices | bash=%s param1=action param2=scan terminal=false refresh=true sfimage=arrow.clockwise\n' "$SELF"
	printf 'Disconnect all | bash=%s param1=action param2=disconnect-all terminal=false refresh=true sfimage=stop.circle\n' "$SELF"
	printf -- '---\n'
	ERR=$(awk -F '\t' '$1=="META"{print $4}' "$TMP")
	if [ -n "$ERR" ]; then
		printf '%s | color=#FF9F0A disabled=true\n' "$ERR"
	fi
	rm -f "$TMP"
fi

if [ -f "$DEBUG_FLAG" ]; then
	printf 'Debug logging: on | bash=%s param1=action param2=toggle-debug terminal=false refresh=true sfimage=checkmark.circle\n' "$(self_path)"
else
	printf 'Debug logging: off | bash=%s param1=action param2=toggle-debug terminal=false refresh=true sfimage=circle\n' "$(self_path)"
fi
printf 'Open log file | bash=%s param1=action param2=open-log terminal=false sfimage=text.document\n' "$(self_path)"
log_line "rendered (streaming=$ANY_STREAMING)" 1
