#!/usr/bin/env bash
# Tests for scripts/doubletake-cast.
#
# Everything is stubbed: doubletake, wl-paste, xclip and notify-send. The test
# opens no network connections and casts nothing. It exercises argument
# validation, the daemon path, the direct fallback, and quoting.
set -eo pipefail

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
cast=$root/scripts/doubletake-cast
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT

stub=$scratch/bin
mkdir -p "$stub"
log=$scratch/calls.log
notes=$scratch/notes.log
media=$scratch/clip.mkv
printf 'not really a video\n' >"$media"
# The tool resolves sources with realpath; on macOS /var is a symlink to
# /private/var, so canonicalise the expectation the same way.
if command -v realpath >/dev/null 2>&1; then
	media=$(realpath "$media")
fi
sock=$scratch/doubletake.sock
export STUB_LOG=$log STUB_NOTES=$notes STUB_CLIPBOARD=$scratch/clipboard

: >"$log"
: >"$notes"

cat >"$stub/doubletake" <<'STUB'
#!/usr/bin/env bash
# Record every argument, one per line, with a call separator.
{ printf '#call\n'; printf '%s\n' "$@"; } >>"$STUB_LOG"
if [[ ${STUB_FAIL:-} == play && " $* " == *" play "* ]]; then
	printf 'error: already connected or connecting to 192.0.2.11\n' >&2
	exit 1
fi
if [[ ${1:-} == ctl ]]; then
	shift
	if [[ ${1:-} == -socket ]]; then shift 2; fi
	case ${1:-} in
	status)
		if [[ ${STUB_STATUS_BROKEN:-} == 1 ]]; then
			printf 'dial unix: connect: connection refused\n' >&2
			exit 1
		fi
		printf '{"ok":true,"state":"idle","streams":[{"device":"192.0.2.11","device_ip":"192.0.2.11","state":"%s"}]}\n' \
			"${STUB_STREAM_STATE:-streaming}"
		;;
	devices)
		printf '{"ok":true,"devices":[{"ip":"192.0.2.10"},{"ip":"192.0.2.11"}]}\n'
		;;
	play)
		printf '{"ok":true,"state":"connecting","device_ip":"%s"}\n' "${3:-}"
		;;
	esac
	exit 0
fi
exit 0
STUB

cat >"$stub/wl-paste" <<'STUB'
#!/usr/bin/env bash
cat "$STUB_CLIPBOARD" 2>/dev/null || true
STUB

cat >"$stub/xclip" <<'STUB'
#!/usr/bin/env bash
cat "$STUB_CLIPBOARD.xclip" 2>/dev/null || true
STUB

cat >"$stub/notify-send" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"$STUB_NOTES"
STUB
chmod +x "$stub/doubletake" "$stub/wl-paste" "$stub/xclip" "$stub/notify-send"

export PATH=$stub:$PATH
export DOUBLETAKE_BIN=$stub/doubletake
# Never let a test reach the real daemon socket.
export DOUBLETAKE_SOCKET=$sock

# A Unix socket inode is all the script checks before asking the daemon.
make_socket() {
	python3 - "$sock" <<'PY'
import socket, sys
s = socket.socket(socket.AF_UNIX)
s.bind(sys.argv[1])
s.close()
PY
}

out=
status=0
run() {
	set +e
	out=$("$cast" "$@" 2>&1)
	status=$?
	set -e
}

reset() {
	: >"$log"
	: >"$notes"
}

fail_test() {
	printf 'FAIL: %s\n' "$1" >&2
	printf '  output: %s\n' "$out" >&2
	if [[ -s $log ]]; then
		printf '  commands:\n' >&2
		sed 's/^/    /' "$log" >&2
	fi
	exit 1
}

expect_status() {
	[[ $status == "$1" ]] || fail_test "expected exit status $1, got $status"
}

expect_output() {
	[[ $out == *"$1"* ]] || fail_test "expected output to contain: $1"
}

expect_arg() {
	grep -Fxq -- "$1" "$log" || fail_test "expected doubletake argument: $1"
}

expect_no_command() {
	[[ ! -s $log ]] || fail_test "expected no doubletake invocation"
}

expect_no_play() {
	if grep -Fxq -- 'play' "$log"; then fail_test "expected no play invocation"; fi
}

expect_note() {
	grep -Fq -- "$1" "$notes" || fail_test "expected notification containing: $1"
}

grep -Fq 'Usage:' <("$cast" --help) || fail_test "help does not print usage"

# --- usage errors -----------------------------------------------------------

reset
run --bogus
expect_status 2
expect_output "unknown option"

run a b c
expect_status 2
expect_output "too many arguments"

run --wait=soon
expect_status 2
expect_output "--wait needs a positive number"

# --- source validation ------------------------------------------------------

reset
run "javascript:alert(1)" 192.0.2.11
expect_status 1
expect_output "unsupported URL scheme 'javascript'"
expect_no_command

run "ftp://example.net/a.mkv" 192.0.2.11
expect_status 1
expect_output "unsupported URL scheme 'ftp'"
expect_no_command

run "$scratch/missing.mkv" 192.0.2.11
expect_status 1
expect_output "no such file"
expect_no_command

run "$scratch" 192.0.2.11
expect_status 1
expect_output "not a regular file"
expect_no_command

run "http:///no-host" 192.0.2.11
expect_status 1
expect_output "no host"

run "http://example.net/a b.mkv" 192.0.2.11
expect_status 1
expect_output "whitespace"

run "file://relative/path.mkv" 192.0.2.11
expect_status 1
expect_output "must be an absolute path"

# --- target validation ------------------------------------------------------

reset
run "$media" '192.0.2.11;touch hacked'
expect_status 1
expect_output "invalid receiver address"
expect_no_command

run "$media" -- '-oops'
expect_status 1
expect_output "invalid receiver address"

# Without --, an option-like target is rejected as an option.
run "$media" '-oops'
expect_status 2
expect_output "unknown option"

# A shell metacharacter in the source is a path, never code.
reset
run "; touch $scratch/hacked" 192.0.2.11
expect_status 1
expect_output "no such file"
expect_no_command
[[ ! -e $scratch/hacked ]] || fail_test "source argument was interpreted by a shell"

# --- direct fallback (no daemon socket) -------------------------------------

reset
rm -f "$sock"
run --socket "$sock" "$media" 192.0.2.11
expect_status 0
expect_arg '-target'
expect_arg '-timing'
expect_arg 'ntp'
expect_arg '-video-source'
expect_arg "$media"
expect_arg '192.0.2.11'
expect_output "casting directly"
expect_note "Casting to 192.0.2.11"

reset
run --socket "$sock" "$media"
expect_status 1
expect_output "no receiver given"
expect_no_command

run --socket "$sock" --daemon "$media"
expect_status 1
expect_output "daemon is not available"
expect_no_command

# The file URL and a relative path survive unchanged.
reset
run --socket "$sock" --dry-run "file://$media" 192.0.2.11
expect_status 0
expect_output "file://$media"
expect_no_command

reset
set +e
out=$(cd "$scratch" && "$cast" --socket "$sock" --dry-run clip.mkv 192.0.2.11 2>&1)
status=$?
set -e
expect_status 0
[[ $out == *"$media"* ]] || fail_test "relative path was not resolved"
expect_no_command

# --- daemon path ------------------------------------------------------------

make_socket
reset
printf 'https://example.net/movie.mp4?token=1\n' >"$STUB_CLIPBOARD"
run --socket "$sock"
expect_status 0
expect_arg 'ctl'
expect_arg 'devices'
expect_arg 'play'
expect_arg 'https://example.net/movie.mp4?token=1'
expect_arg '192.0.2.10'
expect_output "casting via daemon"
expect_note "Casting to 192.0.2.10"

reset
run --socket "$sock" "$media" 192.0.2.11
expect_status 0
expect_arg 'play'
expect_arg "$media"
expect_arg '192.0.2.11'
if grep -Fxq -- 'devices' "$log"; then fail_test "explicit target still queried devices"; fi

# --target with the clipboard: the only positional is the source (none here).
reset
printf 'https://example.net/target-option.mp4\n' >"$STUB_CLIPBOARD"
run --socket "$sock" --clipboard --target 192.0.2.11
expect_status 0
expect_arg 'https://example.net/target-option.mp4'
expect_arg '192.0.2.11'

reset
run --socket "$sock" "$media" 192.0.2.11 --target 192.0.2.11
expect_status 2
expect_output "give the receiver once"

reset
DOUBLETAKE_TARGET=192.0.2.11 run --socket "$sock" "$media"
expect_status 0
expect_arg '192.0.2.11'
if grep -Fxq -- 'devices' "$log"; then fail_test "DOUBLETAKE_TARGET still queried devices"; fi

# Clipboard fallback to xclip when wl-paste yields nothing.
reset
printf '' >"$STUB_CLIPBOARD"
printf 'https://example.net/xclip.mkv\n' >"$STUB_CLIPBOARD.xclip"
run --socket "$sock"
expect_status 0
expect_arg 'https://example.net/xclip.mkv'
rm -f "$STUB_CLIPBOARD.xclip"

# Empty clipboard is an error, not a silent no-op.
reset
printf '\n  \n' >"$STUB_CLIPBOARD"
run --socket "$sock"
expect_status 1
expect_output "clipboard is empty"
expect_no_command

# Multi-line clipboard is refused.
printf 'https://example.net/a.mkv\nhttps://example.net/b.mkv\n' >"$STUB_CLIPBOARD"
run --socket "$sock"
expect_status 1
expect_output "control character"
expect_no_command

# A stale socket falls back to direct mode.
reset
STUB_STATUS_BROKEN=1 run --socket "$sock" "$media" 192.0.2.11
expect_status 0
expect_output "casting directly"
expect_arg '-video-source'

# Daemon refusal is reported, not retried as a direct cast.
reset
STUB_FAIL=play run --socket "$sock" "$media" 192.0.2.11
expect_status 1
expect_output "already connected"
expect_note "Cast failed"
if grep -Fxq -- '-video-source' "$log"; then fail_test "daemon refusal fell back to a direct cast"; fi

# --no-notify suppresses notifications.
reset
STUB_FAIL=play run --socket "$sock" --no-notify "$media" 192.0.2.11
expect_status 1
[[ ! -s $notes ]] || fail_test "--no-notify still sent a notification"

# --wait follows the daemon state.
reset
run --socket "$sock" --wait=2 "$media" 192.0.2.11
expect_status 0
expect_output "streaming on 192.0.2.11"

reset
STUB_STREAM_STATE=connecting run --socket "$sock" --wait=1 "$media" 192.0.2.11
expect_status 1
expect_output "did not report a streaming session"

# --dry-run never starts a cast (a daemon probe is allowed).
reset
run --socket "$sock" --dry-run "$media" 192.0.2.11
expect_status 0
expect_output "would run"
expect_no_play

# Option-like sources need --, and are still validated.
reset
run --socket "$sock" -- "--not-a-flag" 192.0.2.11
expect_status 1
expect_output "no such file"
expect_no_play

printf 'doubletake-cast checks passed\n'
