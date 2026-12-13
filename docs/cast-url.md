# Casting from a URL (Stremio, browsers, scripts)

doubletake has two ways to put something on the receiver:

- **screen mirroring** (`doubletake ctl connect`) captures the desktop, composites
  it, and encodes it;
- **media playback** (`doubletake ctl play SOURCE [target]`, or
  `doubletake -video-source SOURCE`) decodes the file or stream and encodes it
  **once** for the receiver canvas. No screen capture, no compositor, no
  generation loss from a prior encode.

This directory ships the plumbing for the second path:

| file | purpose |
|---|---|
| `scripts/doubletake-cast` | command-line wrapper: URL or file (or clipboard) -> receiver |
| `cmd/doubletake-cast-server` | loopback-only HTTP endpoint (`POST /cast`, `GET /health`) |
| `systemd/doubletake-cast-server.service` | user unit for that endpoint (not enabled by this repo) |
| `share/applications/doubletake-cast.desktop` | "Open with" entry for common video types |

None of it modifies Stremio, the doubletake daemon, or the installed
`/usr/bin/doubletake`.

## Install (no root needed)

```sh
# from a doubletake checkout
install -Dm755 scripts/doubletake-cast ~/.local/bin/doubletake-cast
CGO_ENABLED=0 go build -o ~/.local/bin/doubletake-cast-server ./cmd/doubletake-cast-server
install -Dm644 share/applications/doubletake-cast.desktop \
    ~/.local/share/applications/doubletake-cast.desktop
update-desktop-database ~/.local/share/applications 2>/dev/null || true

# optional: the HTTP endpoint as a user service
install -Dm644 systemd/doubletake-cast-server.service \
    ~/.config/systemd/user/doubletake-cast-server.service
systemctl --user daemon-reload
systemctl --user enable --now doubletake-cast-server
```

`~/.local/bin` must be on `PATH` for the `.desktop` entry to find the wrapper;
GNOME sessions include it. The unit's `ExecStart` uses `%h/.local/bin/...`;
edit those two paths if you install the binaries somewhere else.

## `doubletake-cast`

```
doubletake-cast [OPTIONS] [SOURCE] [TARGET]
```

- `SOURCE`: `http(s)://`, `file://`, or a local file path. With no argument the
  clipboard is read with `wl-paste`, falling back to `xclip`. Only a single
  line is accepted.
- `TARGET`: receiver address, or `-t/--target TARGET` (handy with
  `--clipboard`). Defaults to `$DOUBLETAKE_TARGET`, else the first device from
  `doubletake ctl devices`.

If the daemon control socket exists and answers
(`$XDG_RUNTIME_DIR/doubletake.sock`, `/run/user/1000/doubletake.sock` here), the
cast is handed to the daemon with `doubletake ctl play SOURCE TARGET`. The
daemon keeps running the session; the wrapper exits as soon as the daemon
accepts it.

If the socket is missing (or stale) the wrapper runs a foreground sender:

```sh
doubletake -target TARGET -timing ntp -video-source SOURCE
```

That command plays until the media ends, so the wrapper blocks. `-timing ntp`
is explicit because the LG's PTP `SETUP` response omits `timingPeerInfo.ClockID`;
see `HANDOVER.md` for the details.

Options worth knowing:

```sh
doubletake-cast -n URL                      # print the command, cast nothing
doubletake-cast --daemon URL                # fail instead of falling back
doubletake-cast --direct URL                # skip the daemon on purpose
doubletake-cast --socket /path/daemon.sock URL
doubletake-cast --clipboard --target 192.168.8.182
doubletake-cast --wait=45 URL                # exit only once status says streaming
doubletake-cast --no-notify URL
doubletake-cast --clipboard URL              # ignore URL, use the clipboard
```

`--wait` reads `doubletake ctl status` and needs `jq` or `python3`.

Desktop notifications report the start, a failure, and (with `--wait`) the
streaming state. The wrapper validates the scheme and the target and never
evaluates a shell string; a URL such as `; rm -rf /` is just a failed path
lookup.

Exit status: `0` cast started (or finished), `1` failure, `2` usage error.

### Pairing

The media path pairs like any other cast. A first-time PIN prompts on stdin,
which the HTTP endpoint does not have. Pair once interactively:

```sh
doubletake -target 192.168.8.182 -timing ntp -video-source ~/Videos/clip.mkv
# or submit the code to the daemon
doubletake ctl pin 1234
```

After that the saved credentials, or `DOUBLETAKE_CODE` in the service
environment, are used without a prompt.

## HTTP endpoint

`doubletake-cast-server` listens on `127.0.0.1:8765` and refuses to start on a
non-loopback address.

```sh
curl -sS http://127.0.0.1:8765/health
curl -sS -H 'Content-Type: application/json' \
     -d '{"url":"https://example.net/movie.mkv","target":"192.168.8.182"}' \
     http://127.0.0.1:8765/cast
```

`target` is optional; the wrapper then uses the same default as the CLI.

| status | meaning |
|---|---|
| `200` | the wrapper finished during the grace window (a daemon handoff) |
| `202` | the wrapper is still running (a direct cast playing) |
| `502` | the wrapper exited non-zero; `output` carries its stderr |
| `400` / `415` | bad URL or target / body is not `application/json` |
| `413` | body larger than 64 KiB |

`/cast` requires `Content-Type: application/json` on purpose: a cross-origin
browser request then needs a CORS preflight that this server never approves, so
a web page cannot silently cast to the TV. The endpoint has no other
authentication: any local process that can reach `127.0.0.1:8765` can cast, so
keep it on loopback (the server refuses any other bind address). There is no CORS support, so a
bookmarklet cannot call it directly. A script, a `curl` command, or a
`systemd`-user timer can.

From another machine (for example a phone shortcut), forward the port over SSH
rather than exposing it:

```sh
ssh -L 8765:127.0.0.1:8765 desktop   # then POST to 127.0.0.1:8765 on the phone
```

## Stremio

Stremio 1.3.1 is installed as the Flatpak `com.stremio.Stremio`. Two facts bound
what is possible:

1. **An addon cannot do this.** Addons only answer `manifest`, `catalog`, `meta`
   and `stream`; they never see or redirect the stream that another addon
   returned. There is no hook that hands a URL to an external program.
2. **This build has no configurable external player.** Its local backend
   (`/var/lib/flatpak/app/com.stremio.Stremio/current/active/files/libexec/stremio/server.js`)
   hardcodes the external player list to VLC, mpv, bomi, MPC-BE and Celluloid,
   resolved from fixed paths, and launches them with `flatpak-spawn --host`.
   The Flatpak permissions
   (`flatpak info --show-permissions com.stremio.Stremio`) grant neither host
   filesystem access nor `org.freedesktop.Flatpak`, so it cannot see `/usr/bin`
   of the host nor spawn a host program. There is also no
   external-player setting in `~/.var/app/com.stremio.Stremio` (only
   `.stremio-server/server-settings.json`, and that was not modified).
   Consequently "click play in Stremio -> TV" is not available without patching
   Stremio; do not add files to its sandbox for this.
3. Stremio's own casting (`stremio-cast`) targets Chromecast, DLNA/UPnP and
   DIAL renderers. The LG offers AirPlay, which Stremio does not speak.
   doubletake is the bridge.

The workable flow is therefore "copy the stream URL, cast it":

1. Start the doubletake daemon (already enabled here; otherwise
   `systemctl --user start doubletake`).
2. In Stremio, get the direct media URL of the stream you want:
   - if the player/stream list offers **Copy stream link** (the web UI at
     `web.stremio.com` provides it in some versions), use it;
   - otherwise take the URL that the stream addon returns (the player source).
     Torrent-based addons usually hand out
     `http://127.0.0.1:11470/<infoHash>/<fileIndex>` served by Stremio's own
     server, which doubletake can fetch while Stremio runs. Debrid/HTTP addons
     hand out their own URL, often with a short-lived token.
3. Cast it:

   ```sh
   doubletake-cast                              # clipboard, first discovered receiver
   doubletake-cast --clipboard --target 192.168.8.182
   doubletake-cast --wait=60 https://example.net/movie.mkv 192.168.8.182
   ```

4. Stop it with `doubletake ctl disconnect` (or
   `doubletake ctl disconnect 192.168.8.182` for one receiver).

What the media path supports is whatever the installed GStreamer can demux and
decode. This host has `qtdemux`, `matroskademux`, `hlsdemux`, `dashdemux`,
`souphttpsrc`, `avdec_h264` and `avdec_aac`, so progressive MP4/MKV and HLS
playlists work; DRM-protected streams do not, and a URL that expires quickly
may be gone before the first frame if the token is short-lived.

Subtitles, episode playlists, and HDR-specific display modes are not part of
this wrapper. Casting the file directly is still the only route that avoids a
second generation of encoding.

## "Open with" from a file manager

`share/applications/doubletake-cast.desktop` registers the wrapper for common
video MIME types (`video/mp4`, `video/x-matroska`, `video/webm`,
`video/x-msvideo`, `video/quicktime`, `video/mpeg`, `video/mp2t`,
`video/x-flv`, `video/ogg`, `video/3gpp`, `video/x-ms-wmv`). Right-click a file
-> *Open With* -> *Cast to AirPlay (doubletake)*, or:

```sh
gio open ~/Videos/clip.mkv   # after making the entry the default, if desired
xdg-mime default doubletake-cast.desktop video/mp4
```

The entry deliberately does **not** register `x-scheme-handler/http(s)`: that
would advertise the caster as a browser/URL handler, and the clipboard flow
already covers links. To opt in, copy the `.desktop` file to
`~/.local/share/applications/`, append
`x-scheme-handler/http;x-scheme-handler/https;` to its `MimeType`, and run
`update-desktop-database`.

## Notes and limits

- One source, one receiver per invocation. For a second TV, run the wrapper
  again with an explicit target; the daemon can hold several sessions.
- The wrapper never writes outside the daemon's own state and the log file that
  `doubletake-cast-server` creates per request in `$TMPDIR` (mode 0600, removed
  after the request or the detached cast ends).
- The endpoint relies on `doubletake-cast` being on `PATH`, in
  `$DOUBLETAKE_CAST`, or passed with `-cast`.
- Screen mirroring and media playback share the daemon's encoder budget; a
  media cast does not capture the screen, so stop any active mirror to that
  receiver first (`ctl disconnect <ip>`).
