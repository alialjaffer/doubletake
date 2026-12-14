# doubletake handover

State of the local doubletake setup: what works, what was measured, what broke,
and what to build next.

Last updated: 2026-12-13 (Stremio/Fedora session).

Hardware / environment:

- Host: Fedora, GNOME Shell 51.1 on Wayland, NVIDIA GPU (NVENC HEVC/H.264).
- Display: Acer XB271HU, 2560x1440 @ 165 Hz (DP-2).
- Receiver: LG 55UQ75006LG ("[LG] webOS TV UQ75006LG"), 192.168.8.182, 4K panel.
- Upstream: https://github.com/omarroth/doubletake (GPL, v0.7.0)
- Private fork: https://github.com/alialjaffer/doubletake (`origin` in `~/doubletake`)

---

## 1. Built and working

### 1.1 PTP -> NTP fallback (branch `local/ntp-fallback`, commit `b252561`)

The LG advertises PTP but its SETUP response omits
`timingPeerInfo.ClockID` and returns `timingPort:0`. Upstream v0.7.0 retries the
control connection **once, immediately**, while the TV restarts its AirPlay
service -> `connection reset by peer` and the cast always fails:

```
PTP timing unavailable (configure PTP media clock: receiver did not establish a
PTP clock: SETUP response omitted timingPeerInfo.ClockID); reconnect for NTP:
refresh receiver info: ... connection reset by peer
```

Fix applied is upstream PR #96 (`theskimountaineer:ntp-fallback-retry`):

- `reconnectForNTPFallback`: retries the replacement control connection every
  2 s inside a 60 s window instead of once.
- `-timing auto|ntp` flag: `ntp` skips PTP entirely (also wired to daemon mode
  through `Config.ForceNTP`).

With `-timing ntp` a cast reaches `mirror session ready` in ~4 s, verified
end-to-end through the daemon (`timing_protocol: NTP`, 3840x2160 HEVC, audio up).

### 1.2 Installed binary

`/usr/bin/doubletake` is the fork build, not the v0.7.0 release:

```
$ doubletake --version
doubletake pr96 (b252561c4249)
```

Built from the fork; the build does not need root (see
`~/bin/build-doubletake.sh`). Fedora has the GStreamer runtime but not the
`-devel` headers, so the script downloads `gstreamer1-devel`,
`gstreamer1-plugins-base-devel`, `libdrm-devel` as RPMs, unpacks them into a
private sysroot and points `PKG_CONFIG_PATH` / `CGO_CFLAGS` / `CGO_LDFLAGS` at
it. Without those headers the build fails on `gstreamer-1.0`, `gstreamer-app-1.0`,
`gstreamer-video-1.0`, then `libdrm`.

### 1.3 Daemon

```
# ~/.config/systemd/user/doubletake.service.d/timing.conf
[Service]
ExecStart=
ExecStart=/usr/bin/doubletake -daemonize -timing ntp -bitrate 12000
```

Note the empty `ExecStart=` first: without it the drop-in *appends* a second
`ExecStart` and systemd refuses to start the unit.

Enabled and running (`systemctl --user status doubletake`), socket at
`/run/user/1000/doubletake.sock`, continuous mDNS discovery.

### 1.4 GNOME Shell indicator (replaces the bundled KDE plasmoid)

Source: `~/doubletake-status/`
Installed: `~/.local/share/gnome-shell/extensions/doubletake@alialjaffer.com/`
Enabled: yes, in `org.gnome.shell enabled-extensions`.

Native panel indicator, modelled on the existing `airpods-status` extension.
It is a thin client over `doubletake ctl` (no protocol reimplementation):

- panel icon: dim when idle, blue when mirroring
- device rows (active first, then by IP): click connects, click again disconnects
- live subtitle per streaming device: `3840x2160 · HEVC · 12.0 Mbps · NTP`
- inline credential row: 4-digit field for on-screen PINs, masked field for
  configured passwords (honours `credential_kind`), Enter submits, X disconnects
- Mute/Unmute audio, Disconnect all, Scan for devices
- "Start doubletake daemon" appears only when the control socket is missing
- polls `status` every 3 s and `devices` every 20 s, polls never queue behind a
  slow `connect`

Implementation notes worth keeping:

- Only `PopupBaseMenuItem`, `PopupMenuSection`, `PopupSeparatorMenuItem` are
  used. `PopupImageMenuItem` / `PopupSwitchMenuItem` constructors churn between
  Shell releases.
- Style the menu via `menu.actor.add_style_class_name(...)`; `PopupMenuBase` is
  **not** a widget, so `menu.add_style_class_name()` throws.
- `metadata.json` lists shell-version 45-51. Shell 51 marks extensions
  `OUT OF DATE` (and does not load them) if 51 is missing.
- Installed but **not yet loaded**: Shell only scans the extensions directory at
  startup, so this needs a logout/login on Wayland.

Known follow-ups: the extension does not expose volume (`ctl volume`), media
playback (`ctl play`), or per-stream choice when several receivers are active.

### 1.5 KDE plasmoid (installed, unusable here)

The bundled `plasmoid/` was copied to
`~/.local/share/plasma/plasmoids/org.doubletake.plasmoid/` and is valid, but
this host is GNOME: no `plasmashell`, no `kpackagetool6`, no `org.kde.*` QML
modules. Left in place for any future Plasma machine.

---

## 2. Measurements (worth not repeating)

### 2.1 Method

Requested bitrate is honoured exactly. Measured at the socket:

```bash
ss -tin dst 192.168.8.182   # take bytes_sent twice, N seconds apart
```

`-bitrate 25000` -> 25.7 Mbit/s measured; `100000` -> 102.4 Mbit/s. The
`-bitrate` plumbing (CLI -> `Config.Bitrate` -> `StreamConfig` ->
`CaptureConfig` -> `nvh265enc bitrate=`) is honest.

### 2.2 Colour handling is correct already

The CPU capture path emits a correct BT.709 / TV-range stream:

```
color_range=tv  color_space=bt709  color_transfer=bt709  color_primaries=bt709
white -> Y=235, black -> Y=16
```

There is **no** colorimetry code in the capture pipeline (`grep -i colorimetry`
returns nothing); GStreamer's defaults happen to be right. So "colours look
brighter/washed out on the TV" is not a range or matrix bug. Prime suspects, in
order: the TV's own picture mode (Vivid/Standard with dynamic contrast and
colour enhancement; set Filmmaker/ISF, sharpness ~0), then 4:2:0 chroma loss at
low bitrate.

### 2.3 CPU capture path ceilings (real content, valid)

| canvas | fps | bitrate | result |
|---|---|---|---|
| 1920x1080 h264 | 60 | 25000 | stable, 40 s soak, 0 errors, ~40 % of one core |
| 3840x2160 HEVC | 30 | 12000 | stable |
| 3840x2160 HEVC | 30 | 13000+ | `broadcast sink backlog limit exceeded` |
| 3840x2160 HEVC | 60 | any | fails, even at 6000 |
| 2560x1440 HEVC | 30 | any | fails: the TV will not accept a 1440p canvas |

Interpretation: the 4K canvas is upscaled from the 2560x1440 screen by
`videoscale`, and the CPU pipeline cannot sustain 4K at 60 fps. 1080p60 at
25 Mbit/s looks better per pixel (0.20 bpp vs 0.048 bpp at 4K30/12M) but throws
away resolution.

### 2.4 Relay budget constants

`internal/airplay/capture_broadcast.go`:

- `broadcastSinkQueueBytes = 8 << 20` (8 MiB)
- `broadcastSinkFrameQueueDuration = 250 * time.Millisecond`
  (~15 frames at 60 fps, ~7 at 30 fps)

Exceeding either aborts the sink with `broadcast sink backlog limit exceeded`.
The 8 MiB comment assumes "the maximum supported 12 Mbit/s bitrate"; both
constants are sized for the CPU path and would need revisiting for any
high-bitrate work.

### 2.5 Black-frame detector (use this, it is cheap)

NVENC does **not** pad a CBR target when the picture is static black, so encoded
bytes per frame distinguish black from content:

| content | bytes/frame at 1080p30 CBR 20 Mbit/s |
|---|---|
| black | 0.2 KB (target would be 83.3 KB) |
| smpte bars | 96.8 KB |

Consequence: socket throughput is a valid black-detector. A live stream pushing
`-bitrate 100000` measured 102.4 Mbit/s; black at 60 fps would be ~0.1 Mbit/s.
Use `bytes/frame` (or a decode + Y-max check) as the gate for any capture change;
never accept "state=streaming" as evidence.

### 2.6 GL capture path: works live, and the trap I fell into

Goal was to move scale + colour conversion to the GPU, since the CPU path runs
`videoconvert` (x2), `videoflip`, `videoscale` and `compositor` on CPU before
NVENC. A fourth Wayland plan was added (branch `wip/gl-capture`, `8e843c8`):

```
pipewiresrc (DMABuf) ! glupload ! glcolorconvert ! glcolorscale
  ! glvideoflip ! glcolorconvert(->NV12) ! gldownload
  ! compositor(pace) ! queue ! nvh265enc
```

A leaky head queue (`queue max-size-buffers=2 leaky=downstream`) is required:
the GPU path drains the portal's startup burst instantly, and the relay budget
in `capture_broadcast.go` (250 ms / ~15 frames) aborts the sink otherwise. That
was the first failure mode observed (`broadcast sink backlog limit exceeded`
about 2 s after streaming began) and the leaky queue fixed it.

Measured, real content, back-to-back on the same TV:

| config | CPU path | GL path |
|---|---|---|
| 1080p60 @ 25 Mbit/s | 39.5 % of a core | **13 %**, 40 s soak, 0 errors |
| 4K30 @ 12 Mbit/s | 39.7 % | 20 % |
| 4K30 @ 20 Mbit/s | fails (13 M is the CPU-path ceiling) | works |
| 4K60 @ 12 / 25 Mbit/s | fails even at 6 M | works, 23-27 % CPU, 40 s soak |
| 4K60 @ 100 Mbit/s | - | works, 102.4 Mbit/s measured, 29 % CPU |

So the earlier CPU-path "receiver ceilings" (4K capped ~12 Mbit/s, 60 fps
impossible) were **sender limits**, not the TV. With the GPU path: 4K60 and
100 Mbit/s both work.

### The trap

A standalone `gst-launch` reproduction using a system-memory source looked like
it proved the path sends black:

```
videotestsrc (system memory) ! glupload ! glcolorconvert -> NV12 -> nvh265enc
  = 20 white frames -> 724 bytes -> decoded Y=16/16 (black)
glupload ! gldownload -> all zeros (RGBA, OpenGL3, desktop GL, EGL/GLES2)
```

I concluded the whole GL path was broken and retracted the numbers. **That was
wrong.** The failing piece is `glupload`'s *system-memory upload* path only:

- GL context creation succeeds: `OpenGL ES 3.2 NVIDIA`, RTX 4070 Ti SUPER, EGL/Wayland
- `gltestsrc` (GL-native) -> `gldownload` gives real pixels (R 0..255)
- system-memory -> GLMemory upload gives zeros, and I420/NV12 upload does not
  even negotiate; RGBA negotiates but yields zeros
- the live pipeline uploads **DMABuf** (`EGLImage` import), a different code
  path, and that one works - proven by throughput: 102.4 Mbit/s cannot be black
  (~0.1 Mbit/s), see 2.6

Lesson: a reproduction that swaps the source's memory type does not validate the
real pipeline. Gate on decoded pixels or bytes/frame instead.

### Still true / open

- `nvh265enc` accepts `video/x-raw(memory:GLMemory)` and `CUDAMemory`.
- `glcolorscale` is RGBA-only, and `glvideoconvert` / `glvideorate` are not
  installed. Frame pacing stays with `compositor` (`force-live=true` + a
  `framerate=N/1` caps), which is system-memory only - hence the `gldownload`
  before the pacer. Feeding NVENC straight from GLMemory would encode every
  compositor commit (165 fps on this panel).
- `glcolorscale` has no `add-borders`, so a source whose aspect ratio differs
  from the receiver canvas is **stretched**. This is why the plan is behind
  `DOUBLETAKE_GL_CAPTURE=1`.
- Exact TV ceiling is between 100 and 120 Mbit/s: 100 verified with real
  content; 110/120 attempts failed and crashed the TV's AirPlay service, but
the receiver was already flaky from repeated sessions, so re-measure on a
  freshly power-cycled TV before trusting that number.

---

### 2.7 Receiver fragility (important for testing)

Rapid connect/disconnect cycles wedge the LG's AirPlay service: port 7000 starts
refusing connections and 4K casts fail on *both* old and new binaries. It
self-recovers after ~20-60 s, otherwise power-cycle the TV. Several early
"4K is broken" conclusions in this project were this, not code.

Sufficiently aggressive bitrates also crash the TV's AirPlay daemon outright
(observed once at 150 Mbit/s).

---

## 3. What broke: system-memory GL upload (environment, not our code)

See 2.7. `glupload` from system memory produces zeros on this machine
(GStreamer 1.28.9 + NVIDIA driver), while DMABuf import works. Standalone
`gst-launch` tests that feed system-memory sources into the GL path are
meaningless here; use the real portal path or a decoded-pixel assertion.

This is worth knowing for any future GPU work, but it is not a defect in
`wip/gl-capture`.

---

## 4. To build, in priority order

Status at 2026-12-13 (all landed on `main` unless noted):

- **P1 GL path: DONE.** Adopted the `gpu-or-cpu-opt` builder (CPU-convert to
  NV12 first - packed RGB EGLImage import renders black on this NVIDIA driver,
  planar NV12 does not - then `glvideomixer` sizing-policy letterboxing, BT.709
  caps pinned, download pinned to SystemMemory). `-capture-backend` flag added
  on top. Verified by `scripts/verify-capture-frames.sh`: system and GL white /
  black / letterbox all pass with correct luma. The earlier "GL is broken"
  conclusion was wrong: only the packed-RGB system-memory upload path fails.
- **RAW-TS through dt-cast: DONE.** Chunked/no-length upstream tested end to
  end; upstream read timeout removed so buffering live feeds are not killed.
- **Native HTTP headers: DONE.** `CaptureConfig.MediaUserAgent/MediaReferrer/
  MediaHeaders`, plumbed to `ctl play --user-agent/--referrer/--header` and
  `-media-*` flags, applied via playbin `source-setup` (C hook). Covers direct
  streams; HLS fragments from hlsdemux's internal fetchers are not covered -
  dt-cast's proxy remains the answer there.
- **yt-dlp resolution in dt-cast: DONE.** YouTube/Vimeo/Twitch/etc. page URLs
  resolve via `yt-dlp -g -f best` (or `--resolve` / `DT_CAST_RESOLVE=1`).
- **dt-cast + doubletake-cast merged: DONE.** One Python tool
  (`scripts/doubletake-cast`): CLI mode preserves the old bash wrapper's
  contract (options, messages, exit codes; its shell tests pass unchanged),
  mpv mode (`--mpv`, or invoked as `mpv`/`dt-cast`) keeps the IPC shim,
  header proxy, HLS rewriting and yt-dlp. `extras/dt-cast` removed.
- **Buffering: characterised.** Media casts bypass the broadcast relay, so
  source stalls freeze and resume without dying. Screen mirroring detaches
  after 250 ms of queued frames. TV-side write stalls over 2 s end any stream.
- **P2 ceiling: DONE for practical purposes.** 4K60 at 100 Mbit/s verified
  with real content (throughput proof, section 2.5). 110-120 Mbit/s crash the
  TV's AirPlay service; exact edge needs a few more attempts on a fresh TV.
- **P3 virtual monitor: IMPLEMENTED but ineffective on current mutter;
  working recipe documented.** Portal VIRTUAL (type 4) creates a 1x1 dummy
  monitor (only mode is 1x1@60) - windows cannot be dragged onto it and the
  capture is one scaled pixel. The portal has no size option. Kernel vkms
  connectors are likewise unusable: mutter only drives the primary GPU and
  ignores card0 entirely (verified: connected + modes present, zero mutter
  reaction). What works: mirror a real second output on the primary GPU
  (spare monitor or dummy dongle) and pick it in the chooser; that session
  was verified live (Lenovo HDMI-1 mirrored to the TV). Expect ~100 ms+
  mirror latency regardless - passive viewing only.
- **P4 Stremio: DONE except a purpose-built UI button.** Cast-from-URL (1)
  and the loopback endpoint (3) shipped. For (2): Stremio's server.js resolves
  its "MPV" external player on Linux to the Flatpak app id `io.mpv.Mpv`
  (lowercase v - the real app is `io.mpv.MPV`, so the slot is permanently
  free). `extras/stremio-mpv-trampoline/` builds a 2 KB Flatpak with that id
  whose only job is to trampoline to the host's dt-cast, so choosing MPV in
  Stremio casts to the TV with no Stremio source changes. Verified:
  discovery symlink + `flatpak run io.mpv.Mpv` reaches dt-cast. Live
  in-Stremio click-through still to be confirmed with the TV awake.
- **P5 HDR: DONE (verified on the LG).** `-hdr` selects NVENC Main10 +
  P010_10LE + BT.2020/PQ for media playback, gated on
  `ReceiverInfo.SupportsHDRMain10()` (codec strings when present, else
  non-SDR mode type/name - the LG advertises HDR10/HLG types with no codec
  strings). No SETUP changes were needed: the type-110 descriptor carries
  no codec fields, and the receiver reads profile/colour from the
  bitstream. Live cast of a Jellyfin HDR10 sample showed the TV's HDR
  icon top-right. Screen capture stays SDR by design.
- **P6 indicator features: DONE.** Volume sliders, cast-from-clipboard, stream
  details, plus file logging (`~/.local/state/doubletake/systray.log`, menu
  toggle for verbose). Extension source now vendored in `gnome-extension/`.
- **P7 fork maintenance: DONE.** `upstream` remote added; all work landed on
  `main`; stale branches removed; `airpods-status` shell-version fixed to
  include 51 (loads at next login).
- **Media PTS robustness: DONE.** Two bugs found by live HDR casts: (1) the
  C `source-setup` hook was connected to `GstPipeline` instead of the playbin
  inside it, silently dropping media headers - now walks the bin tree;
  (2) a buffered file whose PTS lags the receiver anchor underflowed the
  mapping and dropped its tail (510 frames / ~17 s, perceived as end-of-cast
  slowdown while sender RSS stayed flat) - unmappable media PTS now clamps
  to "now" and unmappable frames drop-and-resync instead of ending the
  stream. Sender RAM was NOT filling; the age was downstream buffering.
- **Self-receiver filter: DONE.** `doubletake-cast` default target
  resolution skips this machine's own AirPlay receiver (local IPs), which
  otherwise wins "first free device" on a Mac and fails PIN pairing.
- **macOS daemon dial decay: workaround documented.** A long-lived daemon
  started from a plain SSH/nohup context progressively loses the ability to
  dial (EHOSTUNREACH) while foreground/shell TCP keep working; a fresh
  daemon from a login shell works instantly. Restart the Mac daemon after
  sleep/wake if casts fail with `no route to host`. Root cause unidentified;
  keep an eye on it.
- **TV wedge diagnosis: DONE (dev mode enabled).** The AirPlay service
  (/usr/sbin/airplay, supervised by ls-hubd) dies on session teardown -
  7000 refuses within seconds of a clean disconnect while ping/mDNS stay
  up - and only sometimes self-recovers. Dev-mode SSH works
  (key in ~/.ssh/lgtv55_nopass), but prisoner cannot restart anything: no
  sudo binary, systemctl bus denied, cannot signal root processes, no
  journal access. Remote reset is therefore still manual. Procedure and
  recon are recorded in ~/docs/lgtv-devmode-reminder.md.
- **Google Cast spoofing: CLOSED, will not build.** Stock Chrome/YouTube
  senders require a Google-PKI device-authentication signature; a fake
  receiver is rejected regardless of effort. Copy-link -> dt-cast
  (yt-dlp) remains the YouTube route.


### P1 - Land the GL capture path properly

The GL path works live (see 2.6) and roughly triples CPU headroom. What is
missing before it can be the default:

- **Letterboxing.** `glcolorscale` cannot pad. Options: compute the fitted size
  from the portal stream size and pad on the GPU, put the scale after the pacer
  for mismatched aspects, or fall back to the CPU path when
  `source_ar != canvas_ar`.
- **Replace the env var with a flag.** `-capture-backend auto|gl|system`, and
  wire it through `Config` for daemon mode, the way `-timing` was.
- **Capability probe.** Detect the broken system-memory upload
  (`glupload` from `video/x-raw`, see 2.7) so the plan is only offered when it
  will work, instead of relying on the startup probe.
- **Keep the leaky head queue.** Without it the startup burst trips the relay
  budget within ~2 s.

**Acceptance test for any capture change:** assert bytes/frame (2.5) or decode a
frame and check Y-max. Never accept "state=streaming" as proof of video.

### P2 - Ceiling hunt with real content

Once a path produces real frames, redo the sweep on that path: 4K60 at
25/50/75/100 Mbit/s, verifying frames each time. Expect the 8 MiB / 250 ms relay
constants in `capture_broadcast.go` to become the limiter; they were sized for
12 Mbit/s.

### P3 - TV as a second monitor

The capture currently comes from one ScreenCast portal stream, i.e. the primary
desktop. An extended desktop needs a **virtual output** as the cast target
(`xdg-desktop-portal-gnome` exposes virtual-monitor sources; gnome-remote-desktop
uses them), then capturing that stream instead of the primary. Scope:

- request a virtual monitor from the portal, sized to the receiver canvas
- new `-monitor`/`-extend` mode choosing primary vs virtual source
- decide behaviour when nothing is on the second screen (cursor/blank handling)
- interaction with `-bitrate`/`-fps` and the multi-receiver shared capture

This is a new capture topology, not a tweak to the existing path.

### P4 - Stremio integration

**A Stremio addon cannot do this.** Addons only *supply stream URLs*
(`manifest.json`, `catalog/`, `meta/`, `stream/`) and Stremio plays them in its
own player. An addon cannot see, intercept or redirect the streams that other
addons return, so it cannot hand a stream to doubletake. Stremio 1.3.1 is
installed as Flatpak `com.stremio.Stremio`; its server settings are at
`~/.var/app/com.stremio.Stremio/.stremio-server/server-settings.json`
(`proxyStreamsEnabled: false`, `transcodeMaxWidth: 1920`).

Workable integrations, in order of effort:

1. **Cast-from-URL** (smallest): a `doubletake-cast` wrapper / tray action that
   takes a URL (clipboard or argument) and runs
   `doubletake -video-source URL`. Stremio can copy a stream link; the wrapper
   casts it directly. This uses doubletake's media path, so **no screen capture
   and no generation loss** — one encode instead of decode->composite->capture->re-encode.
2. **External player**: if Stremio's UI supports it, point its external player at
   `doubletake-cast`. This is the only way to make "click play in Stremio" end up
   on the TV.
3. **Local cast HTTP endpoint** (`POST /cast {url}` -> spawns doubletake): useful
   for a browser bookmarklet, a phone shortcut, or the GNOME indicator becoming
   a "cast this URL" dialog.

Also relevant: `doubletake ctl play SOURCE [target]` already exists in daemon
mode, so a cast endpoint may only need to call `ctl play`.

### P5 - HDR

**Done and verified on the LG** (see status block). The rest of this section
is the original scoping analysis, kept for context.

Screen capture is SDR by design; `internal/airplay/capture.go` says the encoder
is kept on 8-bit HEVC Main because "screen capture is SDR ... the sender's HDR
path selects a display HDR mode before using 10-bit video". Receiver-side
plumbing exists but is unused for capture (`receiverHDRCapability`,
`HDRSupportedModes`, `DisplayHDRInfo` in `internal/airplay/client.go`).

Real HDR needs: 10-bit P010 source, BT.2020 primaries, PQ/HLG transfer,
HEVC Main10, receiver advertising HDR, and the correct `-resolution` HDR mode.
For SDR sources it is pointless. For Stremio 4K HDR content, casting the file
directly (P4.1) is the only route that preserves HDR at all.

### P6 - Expose more of the daemon

`doubletake ctl` already supports more than the indicator uses: `volume TARGET
[DB]`, `play SOURCE`, `discover`, `devices`, `pin`. Worth adding to the GNOME
indicator: volume slider, per-device stream details, and a "cast media" entry.

### P7 - Fork maintenance

- `~/doubletake` = fork clone, `origin` = `git@github.com:alialjaffer/doubletake`.
  Upstream is not configured as a remote; add it to cherry-pick:
  `git remote add upstream https://github.com/omarroth/doubletake`
- Branches: `local/ntp-fallback` (working, deployed) and `wip/gl-capture`
  (GL plan that works live; commit message says "BROKEN" because of the
  system-memory-upload trap in 2.5 - the message is misleading, the code is
  not). Rename/squash before it becomes the default.
- Build: `~/bin/build-doubletake.sh [out] [src]` (userspace RPM sysroot recipe,
  reused sysroot at `/tmp/dt-gstroot`; re-extract if `/tmp` is cleared).
- Deployment is manual: build, `sudo install -m755 <binary> /usr/bin/doubletake`,
  `systemctl --user restart doubletake`.
- The GNOME indicator lives outside the fork in `~/doubletake-status/`
  (installed copy in the extensions dir). Consider its own repo.
- `airpods-status@alialjaffer.com` is currently `OUT OF DATE` on Shell 51
  (metadata stops at 50) and therefore not loading.

---

### Live verification checklist (next TV session, in order)

TV must be awake with AirPlay up first (7000 accepts). The TV wedges its
AirPlay service after most sessions, so expect to reset it between items.

1. **HDR tail re-check** (fixed binary): cast the Jellyfin HDR10 sample
   (`-hdr`, foreground or daemon) through EOS; confirm no PTS death and
   HDR icon. Sync first if needed:
   `sudo install -m755 ~/bin/doubletake-fork /usr/bin/doubletake`.
2. **Media header proof**: UA-gated upstream on 127.0.0.1:18768
   (`/tmp/fake-upstream-ua.py`, serves `/tmp/real-seg.ts`, logs UA to
   `/tmp/upstream-ua.log`; recreate both if /tmp was cleared). Cast
   `http://127.0.0.1:18768/live.ts` with `-media-user-agent TestAgent/1.0`
   (or via `ctl play --user-agent=...`) and confirm the upstream log shows
   the header arriving through playbin.
3. **Stremio (Fedora)**: Player options -> MPV (NOT the cast icon - that is
   the DIAL path and fails 701 by design on this TV). Trampoline is
   installed (`io.mpv.Mpv`); watch `journalctl --user -u doubletake -f`.
4. **IPTVnator (Mac)**: MPV path `/Users/alialjaffer/.local/bin/dt-cast`,
   play a channel with MPV. Restart the Mac daemon first if the Mac slept
   (see macOS dial decay above).
5. **Stremio (Mac)**: MPV external player (symlink at /usr/local/bin/mpv
   already done). SwiftBar tile needs its one-time first-run setup click.
6. **Ceiling probe LAST**: 4K60 mirror at -bitrate 110000 for ~20 s.
   Overshoot crashes the TV's AirPlay service; reset afterwards and do
   not re-attempt above 100 Mbit/s without expecting that.

## 5. Quick reference

```bash
# status / devices
doubletake ctl status; doubletake ctl devices
# cast / stop
doubletake ctl connect 192.168.8.182
doubletake ctl disconnect
# volume, media
doubletake ctl volume 192.168.8.182 -20
doubletake ctl play /path/or/url 192.168.8.182
# direct media cast, no screen capture (one encode, keeps the source quality)
doubletake -target 192.168.8.182 -timing ntp -video-source <file-or-url>
# rebuild + deploy to BOTH /usr/bin and the daemon binary, then verify
~/bin/deploy-doubletake
```

Files touched outside the repo:

- `~/.config/systemd/user/doubletake.service.d/timing.conf`
- `~/.local/share/gnome-shell/extensions/doubletake@alialjaffer.com/`
- `~/doubletake-status/` (extension source)
- `~/bin/build-doubletake.sh`, `~/bin/doubletake-pr96`, `~/bin/doubletake-gl` (broken)

---

## 6. Stremio on Fedora: what was actually broken

Started as checklist item 3. Two real bugs were found and fixed; the UI
problem and two casting symptoms are documented as open/unreproduced rather
than claimed as solved. Read 6.6-6.10 for the current state.

### 6.1 `-hdr` was never actually working on this GStreamer build

`nvh265enc` in GStreamer 1.28.9 exposes **no settable `profile` property**
(it appears only as a sink-pad *capability*). The HDR candidate in
`selectGstHEVCEncoder` passed `profile=main-10`, so `gst_parse_launchv`
rejected the entire pipeline:

```
WARNING: erroneous pipeline: no property "profile" in element "nvh265enc"
```

Consequence: every `-hdr` media cast died while building the graph. The
earlier "HDR verified on the LG" result predates this GStreamer version (or
was read from a log line that only announces the *selection*, before the
graph is built). **`[CAPTURE] using ... Main10 HDR` is NOT proof of video** -
same trap as section 2.5.

Fix: dropped `profile=main-10`. The Main10 profile is implied by the P010
input caps and NVENC derives it. Verified by encoding the Jellyfin sample:
output is `profile=Main 10, pix_fmt=yuv420p10le, color_transfer=bt2020-12,
color_primaries=bt2020`.

### 6.2 `-hdr` on a non-HDR source is now harmless

`-hdr` was an assertion, not a request: it forced P010 + `bt2020,transfer=smpte2084`
onto *any* media source. On an 8-bit SDR file that mislabels colour (and would
have shown a false HDR badge on the TV).

Fix: `PrepareCapture` now runs `sourceIsHDR()` first and downgrades to SDR when
the source is not confirmed 10-bit with a PQ/HLG transfer:

- probe via `ffprobe` (`pix_fmt`, `color_transfer`), 8 s timeout, before SETUP
- requires BOTH 10-bit pix_fmt AND `smpte2084`/`arib-std-b67` transfer
- 8-bit-but-tagged-PQ counts as SDR (re-encoding 8-bit data as PQ is banding + a false badge)
- missing ffprobe, missing file, unreadable URL, timeout => SDR (fails safe)

Logs `[CAPTURE] -hdr ignored: source is not 10-bit HDR; using SDR HEVC`.

Verified: `-hdr` on an SDR 1080p H.264 clip logs the ignore line and plays as
`NVENC HEVC Main hardware encoding`.

### 6.3 dt-cast mpv mode crashed on local files (proxy on a path)

mpv mode wrapped **every** source through the header proxy, including local
paths. `urlparse("/tmp/x.mkv").hostname` is `None`, so the proxy raised:

```
TypeError: expected string or bytes-like object, got 'NoneType'  (http/client.py _validate_host)
```

This made the Stremio trampoline fail for any local/cached file - the common
case for torrent streams already on disk. CLI mode already skipped the proxy
when there was nothing to inject; mpv mode did not.

Fix in `~/bin/doubletake-cast`:

- new `_is_remote_source(url)` - true only for http(s) with a hostname
- `Cast.play()` proxies only remote sources; local paths / `file://` go direct
- `ProxyHandler._handle` also returns 502 (instead of a traceback) when a
  decoded target has no host

### 6.4 Daemon needed `-hdr` (now set)

The running daemon had no `-hdr`, so every `ctl play` / trampoline cast was
SDR regardless of source. Drop-in now ends with `-hdr`:

```
ExecStart=/home/alialjaffer/bin/doubletake-fork -daemonize -timing ntp
  -capture-backend auto -resolution max -fps 60 -bitrate 40000
  -target-latency-ms 100 -hdr
```

Because of 6.2, leaving `-hdr` on permanently is now safe: SDR sources fall
back automatically, HDR sources get Main10/PQ.

### 6.5 Verified chain

`flatpak run io.mpv.Mpv /tmp/hdr-sample.mkv` (exactly what server.js runs)
-> trampoline -> host dt-cast -> daemon -> `Main10 HDR encoding`, no traceback,
clean `cast ended`. Tests: `go test ./internal/airplay ./internal/daemon` pass.

Still open: clicking play inside the Stremio UI itself, and confirming the
TV shows the HDR badge for the HDR sample (the bitstream is right; needs eyes
on the panel).

### 6.6 Corrections and live results (later same session)

**The `-hdr` probe must not block SETUP, but may not be disabled either.**
A first fix skipped probing remote sources entirely. That broke the one case
P5 was built for: the Jellyfin HDR10 test video is a *remote* URL and takes
~3 s to probe. Current behaviour: every source is probed with a **5 s** cap;
on timeout the cast proceeds as SDR and says so:

```
[CAPTURE] HDR source probe timed out after 5s; casting as SDR
[CAPTURE] source is not 10-bit HDR; using SDR HEVC     # probe ok, SDR source
```

Verified live, both streaming to the LG (killed by the test timeout, not
error): Jellyfin HDR10 URL -> `Main10 HDR encoding`; Stremio 2:1 SDR URL ->
`Main hardware encoding`.

**The real Stremio source was a 10-bit SDR remux, not HDR:**

```
/3ef345918d429435f59a24d9239ee81289029345/0?
  hevc Main 10, 2160x1080 (2:1), yuv420p10le, bt709/bt709, range=tv
  eac3 "Dolby Digital Plus + Dolby Atmos", 48 kHz, 5.1(side)
  4x subrip
```

So `source is not 10-bit HDR` was **correct**, not a bug: 10-bit depth alone is
not HDR, the transfer is bt709.

**Its aspect ratio is 2.00:1 vs the TV's 1.778:1** -> pillarboxing is expected
for this title (bars left/right). That is geometry, not a defect.

**"Pink bars" was NOT reproduced.** Frames decoded from that URL
(`videoconvert` -> NV12/bt709, and the RGBA path) contained no magenta; the
apparent magenta readings were rounding noise (RGB 2-5/255) inside a 99.7%
black credits frame. Any earlier claim that pink was confirmed was wrong.
Still unexplained if seen on the panel: suspects are the GL backend
(`-capture-backend auto`) and the TV's own picture mode (2.2). Distinguish with
`-capture-backend system`.

**Silence was not the audio path refusing to start.** The media graph now logs
its audio decision, because "no sound" was previously indistinguishable from a
muted TV:

```
[CAPTURE] media audio enabled
[CAPTURE] receiver negotiated no audio stream; casting video only (no sound)
[CAPTURE] media audio disabled (-no-audio); video only
```

For the Stremio E-AC3 5.1 source the log says `media audio enabled`, and
`playbin` decodes E-AC3 here (`avdec_eac3`) with a working 5.1 -> stereo
downmix (`audioconvert` to `channels=2`). E-AC3/Atmos is decoded and downmixed,
not passed through. If sound is missing while the log says `media audio
enabled`, the audio reached the sender and stopped at the receiver/TV side:
check TV volume and `ctl status` (`audio_muted`).

### 6.7 Fedora UI: unresolved, and not a version mismatch

Stremio 1.3.1 / server 4.23.0 already resolves `io.mpv.Mpv`
(`asLinuxPaths("io.mpv.Mpv", ["/usr/bin/mpv"])`), so MPV is a supported
external player. The server-side device list is provably correct:

```bash
curl -s http://127.0.0.1:11470/casting/
# [{"name":"MPV","type":"external","id":"mpv"}, {LG TV, type tv}]
```

Getting there needed TWO overrides; one alone does nothing:

```bash
flatpak override --user --talk-name=org.freedesktop.Flatpak com.stremio.Stremio
flatpak override --user --filesystem="$HOME/.local/share/flatpak:ro" com.stremio.Stremio
```

- talk-name grants *execution* of host commands.
- the filesystem grant is what makes `fs.existsSync` pass. `~/.local/var:ro`
  is NOT enough: `~/.local/var/flatpak/app/io.mpv.Mpv` is a symlink into
  `~/.local/share/flatpak`, and Flatpak will not follow a symlink out of a
  shared subtree. Share the real target.

Despite that, **the UI still does not show MPV on this Fedora box**, while the
Mac does. Server detection is correct, so the remaining gap is in the webview
UI layer, not in detection or version. Do not re-derive this from `server.js`
without querying `/casting/` first - it is the only reliable check.

Cost of the overrides: Stremio runs third-party addon JavaScript and now has
broad host-execution rights. Revert both with
`flatpak override --user --reset com.stremio.Stremio`, which also re-hides MPV.

### 6.8 Audio: proven correct at the sender (2026-12-14)

No TV needed for this one. Running the media pipeline's own audio chain for
the Stremio source and writing raw PCM:

```bash
gst-launch-1.0 playbin uri="$(cat /tmp/url)" flags=audio video-sink=fakesink \
  audio-sink="queue ! audioconvert ! audioresample \
    ! audio/x-raw,rate=48000,channels=2,format=S16BE,layout=interleaved \
    ! audiobuffersplit output-buffer-duration=1 ! filesink location=/tmp/a.raw"
```

Analysing 2863 s of stereo PCM sampled across the file:

- peaks reach 32768 (full scale), RMS up to ~19k and varying -> real programme
audio, not silence and not stuck DC
- L and R differ -> a genuine 5.1 downmix, not mono duplicated
- ~0.2 % of samples at full scale -> normal for film audio, no hard clipping

So E-AC3 5.1 Atmos is decoded and downmixed correctly, and audio leaves the
sender. **If a cast is silent while the log says `media audio enabled`, the loss
is at the receiver/TV end** - TV volume, `ctl status` `audio_muted`, or the TV
muting the AirPlay audio stream. Do not go looking for a decode bug in the
pipeline first; it has been measured correct.

### 6.9 Binary drift (fixed by tooling)

The daemon used to run `~/bin/doubletake-fork` while the CLI was
`/usr/bin/doubletake`. They drifted: after the 6.6 fixes `/usr/bin/doubletake`
was a build without the 5 s probe or the audio logging, which silently changes
how a CLI cast behaves versus a daemon cast.

`~/bin/deploy-doubletake [BINARY]` now installs one build to both paths,
verifies the hashes match, restarts the daemon and prints each consumer's
version. Use it instead of `install` + `systemctl restart` by hand.

Both scripts are versioned in the fork as `scripts/build-doubletake.sh` and
`scripts/deploy-doubletake`; `~/bin/` holds the copies that get run.

Invoke `deploy-doubletake` **as yourself** (`~/bin/deploy-doubletake`); it
prompts once for sudo at the `/usr/bin` step. `sudo deploy-doubletake` also
works now that the script resolves the real user, but it needs care:

- `sudo` makes `$HOME=/root`, so the old script looked for
  `/root/bin/build-doubletake.sh` and failed outright.
- `runuser` resets `PATH` to a bare `/usr/bin:/bin`, which loses Linuxbrew and
  therefore `go` (`build-doubletake.sh: go: command not found`).
- `systemctl --user` under sudo needs `XDG_RUNTIME_DIR=/run/user/<uid>` to find
  the desktop session's user manager.

The deploy script now pins `REAL_USER`/`REAL_HOME` from `SUDO_USER`, builds
with the real user's login-shell `PATH`, and `build-doubletake.sh` additionally
self-heals by locating `go` in Linuxbrew, `/usr/local/go` or `~/.local/bin`
before failing. A bare `go: command not found` therefore means the toolchain is
absent, not that the environment was lost.

The unit is deliberately still on `~/bin/doubletake-fork` (no sudo needed for a
daemon-only fix). Switching the unit to `/usr/bin/doubletake` is fine only
after `deploy-doubletake` has run; pointing it at a stale `/usr/bin` build
regresses the daemon.

### 6.10 Still open: the probes block SETUP (design, not yet done)

`sourceIsHDR` runs inside `PrepareCapture`, i.e. before the AirPlay SETUP, so
the 5 s cap is a compromise both ways: a slow torrent endpoint still costs up
to 5 s of handshake, and a legitimately slow HDR source silently loses HDR.

The proper shape is not another timeout tweak:

1. start the receiver handshake and the source probe **concurrently**;
2. if the probe lands before the encoder is committed, use its answer;
3. otherwise start SDR and, if the probe later reports HDR, restart only the
   video encoder (the receiver already reads profile/colour from the
   bitstream, so this needs no new SETUP - see P5).

Until then, `-hdr` is honest but best-effort for URL sources.

### 6.11 macOS deploy (2026-12-14)

`scripts/deploy-doubletake-macos` mirrors the Fedora deploy on the personal Mac
(`ssh prsnl`, macOS 15.6 arm64). The layout there is **not** a copy of Fedora's:

| | Fedora | macOS (prsnl) |
|---|---|---|
| daemon binary | `~/bin/doubletake-fork` | `/opt/homebrew/bin/doubletake` |
| CLI binary | `/usr/bin/doubletake` (sudo) | same file as the daemon |
| supervisor | systemd user unit | none - started by hand, reparents to PID 1 |
| restart | `systemctl --user restart` | `kill` + `nohup ... -daemonize` |
| build | CGO + downloaded RPM sysroot | CGO + Homebrew gstreamer |

Details worth keeping:

- `/opt/homebrew/bin/doubletake` is a **hand-copied build, not a Cellar
  formula**. `brew` will not manage or overwrite it, and it is user-writable,
  so there is no sudo step.
- There is **no LaunchAgent** for the daemon: `launchctl list` shows nothing and
  no plist references it. It is started by hand and reparents to `launchd`
  (PID 1), so **a reboot silently loses the daemon**. The deploy script
  restarts it the same way rather than inventing an agent; a real LaunchAgent is
  still the better long-term fix.
- Builds must be `CGO_ENABLED=1`. Homebrew gstreamer is present and linked
  (`otool -L` shows the four libgst dylibs); a CGO-free build runs the daemon
  but loses all casting, which looks like success until you try to cast.
- The script injects the same ldflags as Fedora's, otherwise `--version` prints
  a bare `devel`.
- Usage: `deploy-doubletake-macos [BINARY]`, or `--check` to report only. Run
  `--check` first; it changes nothing.

**The SwiftBar plugin was living in `/tmp/doubletake.5s.sh`**, so it did not
survive a reboot (and `/tmp` had already been cleared once earlier in this
project). It is now committed as `extras/doubletake.5s.sh`, and the deploy
script installs it to
`~/Library/Application Support/SwiftBar/Plugins/doubletake.5s.sh`.

Verified on prsnl: `doubletake v0.7.0-36-g8e5a934`, daemon running and
answering `ctl status`, GStreamer linked (4 libgst dylibs), plugin installed to
the persistent directory.

### 6.12 Audio encryption review (Opus consultation, 2026-12-14)

An Opus second opinion (via `claude -p --model opus` on the work Mac) ranked
silent-audio causes, with "wrong encryption key or nonce" first. That was
checked against the code and against the public AirPlay 2 wire format, and it
is **not** the cause:

- **The audio key IS sent.** `audioChaChaKey` (32 random bytes) goes into the
  audio stream descriptor as `shk` (`mirror.go` -> `addScreenAudioStreamFields`,
  called with `audioChaChaKey`). The comment on `deriveChaChaKey` that says
  "not RTP audio" refers to the *video* DataStream HKDF path, not to audio
  having no key.
- **The cipher is right.** `newAudioChaCha64AEAD` -> `aead.NewCipher` uses the
  8-byte-nonce, 64-bit-counter ChaCha20-Poly1305, i.e. AirPlay's
  `chacha20_poly1305_init_64x64`.
- **The AAD is right.** `audioChaChaAAD` returns `header[4:12]`, i.e.
  `rtp_timestamp::32 <> ssrc::32`, matching owntone / airplay2-rs / the Elixir
  AirPlay.V2.Crypto docs.
- **The nonce is right in practice.** `defaultAudioChaChaNonceMode()` is
  `counter`, and the reference format is `seq`. These are equivalent here
  because the counter only advances when a packet is built with no
  `reuseNonce`, so counter == seq at all times, and RFC 2198 redundancy reuses
  the nonce without advancing. (Documented reference format:
  nonce = `<<0::32, seq::little-16, 0::48>>`, trailer = `<<seq::little-16,
  0::48>>`; ours is the same 8 bytes whenever counter == seq.)

**New suspect, unverified: volume is never sent on this TV.** The LG reports
`initialVolume: unavailable` (`volumeControlType: 3`). `receiverVolumeFromInfo`
then returns `known: false`, and `needsInitialSend()` requires `s.known`, so
**no SET_PARAMETER volume is sent at all**. Whether the receiver then plays at
some previous/zero volume is unknown - the TV's own volume UI is a strong
alternative explanation, since it is per-input and this input may never have
been set.

Test to run with the TV awake, cheapest first:

1. `ctl volume 192.168.8.182 -20` during a cast, then listen. If sound appears,
   the missing initial volume send is the bug.
2. `-no-video` (audio-only) with a 1 kHz tone: distinguishes "audio path broken"
   from "audio fine but inaudible".
3. Opus's receiver-side check: cast the same content from an iPhone or the Mac
   using Apple's own sender. If that is also silent, it is the TV; if it has
   sound, it is us.

Do not re-derive 6.12 from Opus's answer alone: it could not read this fork, so
its "wrong key/nonce" ranking was general advice, and it was wrong here.
