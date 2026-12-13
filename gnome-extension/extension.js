// doubletake GNOME Shell indicator
//
// A top-bar replacement for the Plasma applet in doubletake's plasmoid/
// directory. It is a thin client: every action shells out to
// `doubletake ctl`, and state comes from `doubletake ctl status|devices`.
// Only PopupBaseMenuItem / PopupMenuSection are used so the menu keeps
// working across Shell releases.

import GLib from 'gi://GLib';
import Gio from 'gi://Gio';
import Pango from 'gi://Pango';
import St from 'gi://St';
import * as Main from 'resource:///org/gnome/shell/ui/main.js';
import * as PanelMenu from 'resource:///org/gnome/shell/ui/panelMenu.js';
import * as PopupMenu from 'resource:///org/gnome/shell/ui/popupMenu.js';
import {Slider} from 'resource:///org/gnome/shell/ui/slider.js';
import {Extension} from 'resource:///org/gnome/shell/extensions/extension.js';

const STATUS_POLL_SECONDS = 3;
const DEVICES_POLL_SECONDS = 20;

// File logging: errors and state changes always append to
// ~/.local/state/doubletake/systray.log; routine poll/volume detail only when
// the systray.debug flag file exists (toggled from the menu). The file is
// trimmed to its tail once it grows past LOG_MAX_BYTES.
const LOG_MAX_BYTES = 256 * 1024;
const LOG_KEEP_LINES = 2000;

// `doubletake ctl volume TARGET [DB]` mirrors internal/airplay's receiver
// range: -30 dB (quietest) .. 0 dB (unity), default -20 dB, mute is a
// separate command. Slider's own value is always 0..1, so we map onto it.
const VOLUME_MIN_DB = -30;
const VOLUME_MAX_DB = 0;
const VOLUME_DEFAULT_DB = -20;
const VOLUME_SEND_INTERVAL_MS = 250;

const STATE_CONNECTING = 'connecting';
const STATE_STREAMING = 'streaming';
const STATE_PIN_REQUIRED = 'pin_required';

export default class DoubletakeExtension extends Extension {
    enable() {
        this._ctl = GLib.find_program_in_path('doubletake') ?? '/usr/bin/doubletake';
        this._queue = [];
        this._inFlight = false;
        this._status = null;
        this._devices = [];
        this._daemonDown = false;
        this._lastError = '';
        this._deviceSignature = '';
        this._credentialSignature = '';
        this._credentialEntry = null;
        this._credentialTarget = '';
        this._statusQueued = false;
        this._devicesQueued = false;
        this._lastLoggedState = '';
        this._volumeState = new Map();
        this._volumeItems = new Map();
        this._volumeSignature = '';
        this._volumeDirty = false;

        this._indicator = new PanelMenu.Button(0.0, 'doubletake', false);
        this._icon = new St.Icon({
            icon_name: 'video-display-symbolic',
            style_class: 'system-status-icon doubletake-panel-icon',
        });
        this._indicator.add_child(this._icon);
        this._indicator.menu.actor.add_style_class_name('doubletake-menu');

        this._indicator.menu.connect('open-state-changed', (_menu, open) => {
            if (!open)
                return;
            this._refresh();
            this._refreshDevices();
            this._focusCredential();
        });

        Main.panel.addToStatusArea('doubletake', this._indicator);

        this._buildMenu();

        this._statusTimeout = GLib.timeout_add_seconds(GLib.PRIORITY_DEFAULT,
            STATUS_POLL_SECONDS, () => {
                this._refresh();
                return GLib.SOURCE_CONTINUE;
            });
        this._devicesTimeout = GLib.timeout_add_seconds(GLib.PRIORITY_DEFAULT,
            DEVICES_POLL_SECONDS, () => {
                this._refreshDevices();
                return GLib.SOURCE_CONTINUE;
            });

        this._refresh();
        this._refreshDevices();
        this._log(`indicator enabled (debug logging ${this._debugLoggingEnabled() ? 'on' : 'off'})`);
    }

    // --- file logging ----------------------------------------------------

    _logPaths() {
        const dir = GLib.build_filenamev([GLib.get_user_state_dir(), 'doubletake']);
        return {
            dir,
            log: GLib.build_filenamev([dir, 'systray.log']),
            debug: GLib.build_filenamev([dir, 'systray.debug']),
        };
    }

    _debugLoggingEnabled() {
        try {
            return GLib.file_test(this._logPaths().debug, GLib.FileTest.EXISTS);
        } catch (e) {
            return false;
        }
    }

    _maskUrl(url) {
        return String(url ?? '').replace(/[?#].*$/, '?…');
    }

    _log(message, verbose = false) {
        if (verbose && !this._debugLoggingEnabled())
            return;
        try {
            const paths = this._logPaths();
            GLib.mkdir_with_parents(paths.dir, 0o755);
            const file = Gio.File.new_for_path(paths.log);
            try {
                const info = file.query_info('standard::size', Gio.FileQueryInfoFlags.NONE, null);
                if (info.get_size() > LOG_MAX_BYTES) {
                    const [, contents] = file.load_contents(null);
                    const lines = new TextDecoder().decode(contents).split('\n');
                    const tail = lines.slice(-LOG_KEEP_LINES).join('\n');
                    file.replace_contents(tail, null, false,
                        Gio.FileCreateFlags.REPLACE_DESTINATION, null);
                }
            } catch (e) { /* first run: no file yet */ }
            const stream = file.append_to(Gio.FileCreateFlags.NONE, null);
            stream.write_all(new TextEncoder().encode(`${new Date().toISOString()} ${message}\n`), null);
            stream.close(null);
        } catch (e) {
            // Logging must never break the indicator.
        }
    }

    _toggleDebugLogging() {
        const paths = this._logPaths();
        try {
            GLib.mkdir_with_parents(paths.dir, 0o755);
            if (this._debugLoggingEnabled()) {
                Gio.File.new_for_path(paths.debug).delete(null);
                this._log('debug logging disabled');
            } else {
                Gio.File.new_for_path(paths.debug).replace_contents('', null, false,
                    Gio.FileCreateFlags.REPLACE_DESTINATION, null);
                this._log('debug logging enabled', true);
            }
        } catch (e) {
            this._lastError = `Could not toggle debug logging: ${e.message}`;
        }
        this._render();
    }

    _openLogFile() {
        const paths = this._logPaths();
        try {
            GLib.mkdir_with_parents(paths.dir, 0o755);
            const file = Gio.File.new_for_path(paths.log);
            if (!file.query_exists(null))
                file.create(Gio.FileCreateFlags.NONE, null).close(null);
            Gio.Subprocess.new(['xdg-open', paths.log], Gio.SubprocessFlags.NONE);
        } catch (e) {
            this._lastError = `Could not open log file: ${e.message}`;
            this._render();
        }
    }

    disable() {
        this._log('indicator disabled');
        if (this._statusTimeout) {
            GLib.source_remove(this._statusTimeout);
            this._statusTimeout = null;
        }
        if (this._devicesTimeout) {
            GLib.source_remove(this._devicesTimeout);
            this._devicesTimeout = null;
        }

        this._queue = [];
        this._inFlight = false;
        this._statusQueued = false;
        this._devicesQueued = false;
        this._lastLoggedState = '';
        this._credentialEntry = null;
        this._devicesSection = null;
        this._volumeSection = null;
        this._credentialSection = null;
        this._summaryItem = null;
        this._errorItem = null;
        this._muteItem = null;
        this._disconnectItem = null;
        this._discoverItem = null;
        this._daemonItem = null;
        this._castItem = null;
        this._debugItem = null;
        this._logItem = null;

        for (const state of this._volumeState.values()) {
            if (state.timeout) {
                GLib.source_remove(state.timeout);
                state.timeout = null;
            }
        }
        this._volumeState.clear();
        this._volumeItems.clear();
        this._volumeSignature = '';
        this._volumeDirty = false;

        this._indicator?.destroy();
        this._indicator = null;
        this._icon = null;
    }

    // --- daemon plumbing -------------------------------------------------

    // ctl calls are serialised: discovery can take seconds and must not race a
    // status poll that would then render stale data.
    _run(args, callback = () => {}) {
        this._queue.push({args, callback});
        this._drain();
    }

    _drain() {
        if (this._inFlight || this._queue.length === 0)
            return;

        const {args, callback} = this._queue.shift();
        this._inFlight = true;

        let proc;
        try {
            proc = Gio.Subprocess.new(
                [this._ctl, 'ctl', ...args],
                Gio.SubprocessFlags.STDOUT_PIPE | Gio.SubprocessFlags.STDERR_PIPE);
        } catch (e) {
            this._inFlight = false;
            callback(null, e.message);
            this._drain();
            return;
        }

        proc.communicate_utf8_async(null, null, (p, res) => {
            let error = null;
            let stdout = '';
            try {
                const [, out, err] = p.communicate_utf8_finish(res);
                stdout = (out ?? '').trim();
                if (!stdout)
                    error = (err ?? '').trim() || 'no response from doubletake';
            } catch (e) {
                error = e.message;
            }

            this._inFlight = false;

            if (error) {
                if (args[0] !== 'status')
                    this._log(`ctl ${args[0]} failed: ${error}`);
                callback(null, error);
                this._drain();
                return;
            }

            let response;
            try {
                response = JSON.parse(stdout);
            } catch (e) {
                callback(null, `unreadable response: ${stdout.slice(0, 80)}`);
                this._drain();
                return;
            }

            callback(response, null);
            this._drain();
        });
    }

    _refresh() {
        // A connect can block for tens of seconds (PTP rejection + NTP retry),
        // so never let 3 s polls pile up behind it.
        if (this._statusQueued)
            return;
        this._statusQueued = true;

        this._run(['status'], (response, error) => {
            this._statusQueued = false;

            if (error) {
                this._daemonDown = true;
                this._status = null;
                this._lastError = error;
                if (this._lastLoggedState !== 'down') {
                    this._log(`daemon unreachable: ${error}`);
                    this._lastLoggedState = 'down';
                }
                this._render();
                return;
            }

            if (this._lastLoggedState === 'down')
                this._log('daemon reachable again');
            this._lastLoggedState = response?.state ?? 'ok';

            this._daemonDown = false;
            if (response.ok) {
                this._status = response;
                if (response.error)
                    this._lastError = response.error;
            } else {
                this._status = null;
                this._lastError = response.error ?? 'status failed';
            }
            this._render();
        });
    }

    _refreshDevices() {
        if (this._devicesQueued)
            return;
        this._devicesQueued = true;

        this._run(['devices'], (response) => {
            this._devicesQueued = false;
            if (!response?.ok)
                return;
            this._devices = response.devices ?? [];
            this._deviceSignature = '';
            this._render();
        });
    }

    _discover() {
        this._discoverItem?.setSensitive(false);
        this._run(['discover'], (response) => {
            this._discoverItem?.setSensitive(true);
            if (response?.ok)
                this._devices = response.devices ?? [];
            else if (response?.error)
                this._lastError = response.error;
            this._deviceSignature = '';
            this._refresh();
        });
    }

    _startDaemon() {
        try {
            Gio.Subprocess.new(['systemctl', '--user', 'start', 'doubletake.service'],
                Gio.SubprocessFlags.NONE);
        } catch (e) {
            this._lastError = e.message;
            this._render();
            return;
        }
        GLib.timeout_add_seconds(GLib.PRIORITY_DEFAULT, 2, () => {
            this._refresh();
            return GLib.SOURCE_REMOVE;
        });
    }

    // --- receiver volume -------------------------------------------------

    // ctl volume only works while the receiver has an active audio stream;
    // anything else answers `volume requires a target with active audio`, so
    // the slider is only built for streaming devices that report has_audio.
    _volumeEntry(ip) {
        let state = this._volumeState.get(ip);
        if (!state) {
            state = {
                db: null,
                wantedDb: null,
                lastSentMono: -Infinity,
                timeout: null,
                fetching: false,
            };
            this._volumeState.set(ip, state);
        }
        return state;
    }

    _dbToValue(db) {
        const clamped = Math.min(Math.max(db, VOLUME_MIN_DB), VOLUME_MAX_DB);
        return (clamped - VOLUME_MIN_DB) / (VOLUME_MAX_DB - VOLUME_MIN_DB);
    }

    _valueToDb(value) {
        const db = VOLUME_MIN_DB + (VOLUME_MAX_DB - VOLUME_MIN_DB) * value;
        // Half-dB steps: finer than the receiver reports, coarse enough that
        // a drag does not emit a command per pixel.
        return Math.round(db * 2) / 2;
    }

    _formatDb(db) {
        if (db === null || db === undefined || !Number.isFinite(db))
            return '—';
        // The receiver answers -144 dB while muted.
        if (db < VOLUME_MIN_DB)
            return 'muted';
        const rounded = Math.round(db * 10) / 10;
        return Number.isInteger(rounded)
            ? `${rounded.toFixed(0)} dB` : `${rounded.toFixed(1)} dB`;
    }

    _fetchVolume(ip) {
        const state = this._volumeEntry(ip);
        if (state.fetching || state.db !== null)
            return;

        state.fetching = true;
        this._run(['volume', ip], (response, error) => {
            state.fetching = false;
            // A read can fail while the receiver stops answering; that is not
            // worth an error row, the slider just keeps its last value.
            if (error || !response?.ok)
                return;
            if (typeof response.volume_db !== 'number')
                return;
            state.db = response.volume_db;
            state.wantedDb = state.db;
            this._syncVolumeItem(ip);
        });
    }

    // Dragging sends at most one ctl call per VOLUME_SEND_INTERVAL_MS, plus a
    // final flush on release, so a drag never queues dozens of RTSP requests.
    _setVolume(ip, db, flush = false) {
        const state = this._volumeEntry(ip);
        state.wantedDb = db;

        const now = GLib.get_monotonic_time() / 1000;
        const elapsed = now - state.lastSentMono;
        if (flush || elapsed >= VOLUME_SEND_INTERVAL_MS) {
            this._flushVolume(ip);
            return;
        }
        if (state.timeout)
            return;

        const delay = Math.max(1, Math.round(VOLUME_SEND_INTERVAL_MS - elapsed));
        state.timeout = GLib.timeout_add(GLib.PRIORITY_DEFAULT, delay, () => {
            state.timeout = null;
            this._flushVolume(ip);
            return GLib.SOURCE_REMOVE;
        });
    }

    _flushVolume(ip) {
        const state = this._volumeState.get(ip);
        if (!state || state.wantedDb === null)
            return;

        const db = state.wantedDb;
        state.lastSentMono = GLib.get_monotonic_time() / 1000;

        this._run(['volume', ip, db.toFixed(1)], (response, error) => {
            if (error) {
                this._lastError = error;
                this._render();
                return;
            }
            if (!response?.ok) {
                this._lastError = response?.error ?? `could not set volume on ${ip}`;
                this._render();
                return;
            }
            state.db = typeof response.volume_db === 'number' ? response.volume_db : db;
            this._syncVolumeItem(ip);
        });
    }

    // --- casting a clipboard URL or file ---------------------------------

    _castFromClipboard() {
        St.Clipboard.get_default().get_text(St.ClipboardType.CLIPBOARD,
            (_clipboard, text) => this._castMedia(text ?? ''));
    }

    _castMedia(text) {
        const source = this._mediaSource(text);
        if (!source) {
            Main.notify('doubletake', 'Clipboard has no video URL or file to cast');
            return;
        }

        const target = this._castTarget();
        if (!target) {
            Main.notify('doubletake', 'No receiver found to cast to');
            return;
        }

        this._lastError = '';
        this._log(`cast started: ${this._maskUrl(source)} -> ${target}`);
        this._run(['play', source, target], (response, error) => {
            if (error) {
                this._lastError = error;
                this._log(`cast failed: ${error}`);
            } else if (!response?.ok) {
                this._lastError = response?.error ?? `could not cast to ${target}`;
                this._log(`cast rejected: ${this._lastError}`);
            }
            this._refresh();
            this._refreshDevices();
        });
    }

    _castTarget() {
        const active = this._streams().find(s => this._isActive(s));
        if (active?.device_ip)
            return active.device_ip;
        return this._sortedDevices()[0]?.ip ?? '';
    }

    // `ctl play` takes an http(s) URL or a path to a regular file; anything
    // else is rejected locally instead of round-tripping to the daemon.
    _mediaSource(text) {
        const value = String(text ?? '').trim();
        if (!value)
            return '';

        if (/^https?:\/\//i.test(value))
            return /^https?:\/\/[^\s/?#]+/i.test(value) ? value : '';

        let path = value;
        if (/^file:\/\//i.test(value)) {
            try {
                path = GLib.filename_from_uri(value)[0];
            } catch (e) {
                return '';
            }
        }

        if (path.startsWith('~/'))
            path = GLib.build_filenamev([GLib.get_home_dir(), path.slice(2)]);
        if (!GLib.path_is_absolute(path))
            return '';
        if (!GLib.file_test(path, GLib.FileTest.IS_REGULAR))
            return '';
        return path;
    }

    // --- state helpers ---------------------------------------------------

    _streams() {
        return this._status?.streams ?? [];
    }

    _streamFor(ip) {
        return this._streams().find(s => s.device_ip === ip) ?? null;
    }

    _isActive(stream) {
        return stream?.state === STATE_STREAMING;
    }

    _isBusy(stream) {
        if (!stream)
            return false;
        return stream.state === STATE_CONNECTING ||
            stream.state === STATE_PIN_REQUIRED ||
            Boolean(stream.credential_kind);
    }

    _waitingStream() {
        return this._streams().find(s => this._isBusy(s)) ?? null;
    }

    _sortedDevices() {
        const list = [...this._devices];
        list.sort((a, b) => {
            const aActive = this._isActive(this._streamFor(a.ip)) || this._isBusy(this._streamFor(a.ip));
            const bActive = this._isActive(this._streamFor(b.ip)) || this._isBusy(this._streamFor(b.ip));
            if (aActive !== bActive)
                return aActive ? -1 : 1;
            return String(a.ip).localeCompare(String(b.ip));
        });
        return list;
    }

    _deviceSubtitle(device, stream) {
        if (this._isActive(stream)) {
            const parts = [];
            if (stream.width && stream.height)
                parts.push(`${stream.width}×${stream.height}`);
            if (stream.codec)
                parts.push(String(stream.codec).toUpperCase());
            if (stream.bitrate_kbps)
                parts.push(`${(stream.bitrate_kbps / 1000).toFixed(1)} Mbps`);
            if (stream.audio_only)
                parts.push('audio only');
            if (stream.timing_protocol)
                parts.push(stream.timing_protocol);
            if (parts.length > 0)
                return parts.join(' · ');
            return 'streaming';
        }
        if (this._isBusy(stream)) {
            if (stream.state === STATE_PIN_REQUIRED || stream.credential_kind)
                return stream.credential_kind === 'password' ? 'waiting for password' : 'waiting for PIN';
            return 'connecting…';
        }
        return [device.model, device.ip].filter(Boolean).join(' · ');
    }

    // --- menu construction -----------------------------------------------

    _buildMenu() {
        this._summaryItem = this._labelItem('', 'doubletake-summary');
        this._indicator.menu.addMenuItem(this._summaryItem);

        this._errorItem = this._labelItem('', 'doubletake-error');
        this._indicator.menu.addMenuItem(this._errorItem);

        this._devicesSection = new PopupMenu.PopupMenuSection();
        this._indicator.menu.addMenuItem(this._devicesSection);

        this._volumeSection = new PopupMenu.PopupMenuSection();
        this._indicator.menu.addMenuItem(this._volumeSection);

        this._credentialSection = new PopupMenu.PopupMenuSection();
        this._indicator.menu.addMenuItem(this._credentialSection);

        this._indicator.menu.addMenuItem(new PopupMenu.PopupSeparatorMenuItem());

        this._muteItem = this._actionItem('Mute audio', 'audio-volume-high-symbolic', () => {
            const audioStreams = this._streams().filter(s => this._isActive(s) && s.has_audio);
            const allMuted = audioStreams.length > 0 && audioStreams.every(s => s.audio_muted);
            this._run([allMuted ? 'unmute' : 'mute'], (response) => {
                if (response?.error)
                    this._lastError = response.error;
                this._refresh();
            });
        });
        this._indicator.menu.addMenuItem(this._muteItem);

        this._disconnectItem = this._actionItem('Disconnect all', 'media-playback-stop-symbolic', () => {
            this._run(['disconnect'], (response) => {
                if (response?.error)
                    this._lastError = response.error;
                this._refresh();
                this._refreshDevices();
            });
        });
        this._indicator.menu.addMenuItem(this._disconnectItem);

        this._discoverItem = this._actionItem('Scan for devices', 'view-refresh-symbolic',
            () => this._discover());
        this._indicator.menu.addMenuItem(this._discoverItem);

        this._castItem = this._actionItem('Cast media…', 'edit-paste-symbolic',
            () => this._castFromClipboard());
        this._indicator.menu.addMenuItem(this._castItem);

        this._daemonItem = this._actionItem('Start doubletake daemon', 'media-playback-start-symbolic',
            () => this._startDaemon());
        this._indicator.menu.addMenuItem(this._daemonItem);

        this._indicator.menu.addMenuItem(new PopupMenu.PopupSeparatorMenuItem());

        this._debugItem = this._actionItem('Debug logging', 'system-run-symbolic',
            () => this._toggleDebugLogging());
        this._indicator.menu.addMenuItem(this._debugItem);

        this._logItem = this._actionItem('Open log file', 'text-x-generic-symbolic',
            () => this._openLogFile());
        this._indicator.menu.addMenuItem(this._logItem);
    }

    _labelItem(text, styleClass) {
        const item = new PopupMenu.PopupBaseMenuItem({
            reactive: false,
            can_focus: false,
            style_class: styleClass,
        });
        // PopupBaseMenuItem tags non-activatable rows with this class; the
        // summary should read as normal text rather than disabled text.
        item.remove_style_class_name('popup-inactive-menu-item');
        const label = new St.Label({
            text,
            x_expand: true,
            style_class: 'doubletake-label',
        });
        label.clutter_text.ellipsize = Pango.EllipsizeMode.END;
        item.add_child(label);
        item._textLabel = label;
        return item;
    }

    _actionItem(text, iconName, onActivate) {
        const item = new PopupMenu.PopupBaseMenuItem({style_class: 'doubletake-action'});
        const icon = new St.Icon({icon_name: iconName, style_class: 'popup-menu-icon'});
        const label = new St.Label({text, x_expand: true, style_class: 'doubletake-label'});
        item.add_child(icon);
        item.add_child(label);
        item._textLabel = label;
        item._icon = icon;
        item.connect('activate', () => onActivate());
        return item;
    }

    _deviceItem(device, stream) {
        const active = this._isActive(stream);
        const busy = this._isBusy(stream);

        const item = new PopupMenu.PopupBaseMenuItem({style_class: 'doubletake-device'});
        const icon = new St.Icon({
            icon_name: active
                ? 'media-playback-stop-symbolic'
                : busy ? 'content-loading-symbolic' : 'video-display-symbolic',
            style_class: 'popup-menu-icon',
        });

        const labels = new St.BoxLayout({
            vertical: true,
            x_expand: true,
            style_class: 'doubletake-device-labels',
        });

        const title = new St.Label({
            text: device.name ?? device.ip,
            x_expand: true,
            style_class: active ? 'doubletake-device-title doubletake-device-title-active' : 'doubletake-device-title',
        });
        title.clutter_text.ellipsize = Pango.EllipsizeMode.END;

        const subtitle = new St.Label({
            text: this._deviceSubtitle(device, stream),
            x_expand: true,
            style_class: 'doubletake-device-subtitle',
        });
        subtitle.clutter_text.ellipsize = Pango.EllipsizeMode.END;

        labels.add_child(title);
        labels.add_child(subtitle);
        item.add_child(icon);
        item.add_child(labels);

        item.connect('activate', () => {
            if (active || busy) {
                this._run(['disconnect', device.ip], () => this._refresh());
                return;
            }

            this._lastError = '';
            this._run(['connect', device.ip], (response, error) => {
                if (error)
                    this._lastError = error;
                else if (!response?.ok)
                    this._lastError = response?.error ?? `could not connect to ${device.ip}`;
                else
                    this._lastError = '';
                this._refresh();
            });
        });

        return item;
    }

    _renderDevices() {
        const signature = JSON.stringify([
            this._devices.map(d => [d.ip, d.name, d.model]),
            this._streams().map(s => [s.device_ip, s.state, s.width, s.height, s.codec,
                s.bitrate_kbps, s.has_audio, s.audio_muted, s.credential_kind,
                s.audio_only, s.timing_protocol]),
        ]);

        if (signature === this._deviceSignature)
            return;
        this._deviceSignature = signature;

        this._devicesSection.removeAll();

        if (this._devices.length === 0) {
            this._devicesSection.addMenuItem(
                this._labelItem(this._daemonDown ? 'Daemon not running' : 'No devices found',
                    'doubletake-empty'));
            return;
        }

        for (const device of this._sortedDevices())
            this._devicesSection.addMenuItem(this._deviceItem(device, this._streamFor(device.ip)));
    }

    _volumeItem(stream) {
        const ip = stream.device_ip;
        const state = this._volumeEntry(ip);

        const item = new PopupMenu.PopupBaseMenuItem({
            activate: false,
            can_focus: false,
            style_class: 'doubletake-volume',
        });
        // PopupBaseMenuItem tags non-activatable rows as inactive; the volume
        // row is interactive but should not look disabled.
        item.remove_style_class_name('popup-inactive-menu-item');

        const box = new St.BoxLayout({
            vertical: true,
            x_expand: true,
            style_class: 'doubletake-volume-box',
        });

        const header = new St.BoxLayout({x_expand: true, style_class: 'doubletake-volume-header'});
        header.add_child(new St.Icon({
            icon_name: 'audio-volume-medium-symbolic',
            style_class: 'popup-menu-icon doubletake-volume-icon',
        }));

        const name = new St.Label({
            text: stream.device ?? ip,
            x_expand: true,
            style_class: 'doubletake-volume-name',
        });
        name.clutter_text.ellipsize = Pango.EllipsizeMode.END;
        header.add_child(name);

        const valueLabel = new St.Label({
            text: this._formatDb(state.db),
            style_class: 'doubletake-volume-value',
        });
        header.add_child(valueLabel);

        const slider = new Slider(this._dbToValue(state.db ?? VOLUME_DEFAULT_DB));
        slider.add_style_class_name('doubletake-volume-slider');

        const entry = {item, slider, valueLabel, dragging: false, syncing: false};
        this._volumeItems.set(ip, entry);

        slider.connect('notify::value', () => {
            if (entry.syncing)
                return;
            const db = this._valueToDb(slider.value);
            entry.valueLabel.text = this._formatDb(db);
            this._setVolume(ip, db);
        });

        slider.connect('drag-begin', () => {
            entry.dragging = true;
        });

        slider.connect('drag-end', () => {
            entry.dragging = false;
            this._setVolume(ip, this._valueToDb(slider.value), true);
            // A status poll that landed mid-drag was skipped; rebuild now.
            if (this._volumeDirty) {
                this._volumeDirty = false;
                this._volumeSignature = '';
                this._renderVolumes();
            }
        });

        box.add_child(header);
        box.add_child(slider);
        item.add_child(box);
        return item;
    }

    _syncVolumeItem(ip) {
        const entry = this._volumeItems.get(ip);
        const state = this._volumeState.get(ip);
        if (!entry || !state)
            return;

        entry.valueLabel.text = this._formatDb(state.db);
        if (entry.dragging || state.db === null)
            return;

        entry.syncing = true;
        entry.slider.value = this._dbToValue(state.db);
        entry.syncing = false;
    }

    _renderVolumes() {
        const streams = this._streams().filter(s => this._isActive(s) && s.has_audio);
        const signature = JSON.stringify(streams.map(s => [s.device_ip, s.device ?? '']));

        if (signature !== this._volumeSignature) {
            // Rebuilding mid-drag would yank the handle out from under the
            // pointer, so wait for drag-end instead.
            if ([...this._volumeItems.values()].some(e => e.dragging)) {
                this._volumeDirty = true;
                return;
            }

            this._volumeSignature = signature;
            this._volumeDirty = false;
            this._volumeSection.removeAll();
            this._volumeItems.clear();

            const live = new Set(streams.map(s => s.device_ip));
            for (const [ip, state] of [...this._volumeState]) {
                if (live.has(ip))
                    continue;
                if (state.timeout)
                    GLib.source_remove(state.timeout);
                this._volumeState.delete(ip);
            }

            for (const stream of streams) {
                this._volumeSection.addMenuItem(this._volumeItem(stream));
                this._fetchVolume(stream.device_ip);
            }
        }

        for (const stream of streams)
            this._syncVolumeItem(stream.device_ip);
    }

    _renderCredential() {
        const waiting = this._waitingStream();
        const signature = waiting
            ? `${waiting.device_ip}|${waiting.credential_kind ?? 'pin'}|${waiting.device ?? ''}`
            : '';

        if (signature === this._credentialSignature)
            return;
        this._credentialSignature = signature;

        this._credentialSection.removeAll();
        this._credentialEntry = null;
        this._credentialTarget = '';

        if (!waiting)
            return;

        const kind = waiting.credential_kind ?? 'pin';
        const isPassword = kind === 'password';
        this._credentialTarget = waiting.device_ip ?? '';
        const name = waiting.device ?? waiting.device_ip ?? 'the device';

        const item = new PopupMenu.PopupBaseMenuItem({
            activate: false,
            style_class: 'doubletake-credential',
        });

        const box = new St.BoxLayout({
            vertical: true,
            x_expand: true,
            style_class: 'doubletake-credential-box',
        });

        box.add_child(new St.Label({
            text: isPassword ? `Password for ${name}` : `PIN shown on ${name}`,
            x_expand: true,
            style_class: 'doubletake-credential-hint',
        }));

        const row = new St.BoxLayout({x_expand: true, style_class: 'doubletake-credential-row'});

        const entry = new St.Entry({
            hint_text: isPassword ? 'Password' : '4-digit PIN',
            can_focus: true,
            x_expand: true,
        });
        if (isPassword)
            entry.clutter_text.set_password_char('●');
        else
            entry.clutter_text.set_max_length(4);

        entry.clutter_text.connect('activate', () => this._submitCredential());

        const submit = new St.Button({
            reactive: true,
            can_focus: true,
            style_class: 'doubletake-credential-submit',
            child: new St.Icon({
                icon_name: 'object-select-symbolic',
                style_class: 'popup-menu-icon',
            }),
        });
        submit.connect('clicked', () => this._submitCredential());

        const cancel = new St.Button({
            reactive: true,
            can_focus: true,
            style_class: 'doubletake-credential-cancel',
            child: new St.Icon({
                icon_name: 'window-close-symbolic',
                style_class: 'popup-menu-icon',
            }),
        });
        cancel.connect('clicked', () => {
            const target = this._credentialTarget;
            entry.set_text('');
            if (target)
                this._run(['disconnect', target], () => this._refresh());
        });

        row.add_child(entry);
        row.add_child(submit);
        row.add_child(cancel);
        box.add_child(row);
        item.add_child(box);

        this._credentialSection.addMenuItem(item);
        this._credentialEntry = entry;

        if (this._indicator?.menu.isOpen)
            this._focusCredential();
    }

    _submitCredential() {
        const entry = this._credentialEntry;
        const target = this._credentialTarget;
        if (!entry || !target)
            return;

        const value = entry.get_text().trim();
        const waiting = this._waitingStream();
        const isPassword = (waiting?.credential_kind ?? 'pin') === 'password';

        if (isPassword ? value.length === 0 : !/^\d{4}$/.test(value))
            return;

        entry.set_text('');
        this._run(['connect', target, value], (response, error) => {
            if (error)
                this._lastError = error;
            else if (!response?.ok)
                this._lastError = response?.error ?? 'credential rejected';
            else
                this._lastError = '';
            this._refresh();
        });
    }

    _focusCredential() {
        if (!this._credentialEntry)
            return;

        GLib.idle_add(GLib.PRIORITY_DEFAULT, () => {
            this._credentialEntry?.grab_key_focus();
            return GLib.SOURCE_REMOVE;
        });
    }

    // --- rendering -------------------------------------------------------

    _render() {
        // Callbacks can land after disable() tore the indicator down.
        if (!this._indicator)
            return;

        const streams = this._streams();
        const active = streams.filter(s => this._isActive(s));
        const busy = streams.filter(s => this._isBusy(s) && !this._isActive(s));
        const audioStreams = active.filter(s => s.has_audio);

        if (active.length > 0)
            this._icon.add_style_class_name('doubletake-panel-icon-active');
        else
            this._icon.remove_style_class_name('doubletake-panel-icon-active');

        if (this._icon)
            this._icon.opacity = this._daemonDown ? 128 : 255;

        if (this._daemonDown)
            this._summaryItem._textLabel.text = 'Daemon not running';
        else if (active.length === 1)
            this._summaryItem._textLabel.text = `Mirroring to ${active[0].device ?? active[0].device_ip}`;
        else if (active.length > 1)
            this._summaryItem._textLabel.text = `Mirroring to ${active.length} devices`;
        else if (busy.length > 0)
            this._summaryItem._textLabel.text = `Connecting to ${busy[0].device ?? busy[0].device_ip}`;
        else
            this._summaryItem._textLabel.text = 'Not mirroring';

        this._errorItem._textLabel.text = this._lastError ?? '';
        this._errorItem.visible = Boolean(this._lastError);

        const allMuted = audioStreams.length > 0 && audioStreams.every(s => s.audio_muted);
        this._muteItem.visible = audioStreams.length > 0;
        this._muteItem._textLabel.text = allMuted ? 'Unmute audio' : 'Mute audio';
        this._muteItem._icon.icon_name = allMuted
            ? 'audio-volume-muted-symbolic' : 'audio-volume-high-symbolic';

        this._disconnectItem.visible = streams.length > 0;
        this._discoverItem.visible = !this._daemonDown;
        this._castItem.visible = !this._daemonDown;
        this._daemonItem.visible = this._daemonDown;

        if (this._debugItem) {
            const on = this._debugLoggingEnabled();
            this._debugItem._textLabel.text = on ? 'Debug logging: on' : 'Debug logging: off';
        }

        this._renderDevices();
        this._renderVolumes();
        this._renderCredential();
    }
}
