# doubletake SwiftBar plugin (macOS menu bar)

The macOS equivalent of the GNOME Shell indicator in `gnome-extension/`:
same daemon socket protocol, same feature set (devices with live stream
details, connect/disconnect, PIN entry, per-device volume steppers, mute,
cast-from-clipboard, scan), all driven through `doubletake ctl`.

## Install

```bash
brew install --cask --appdir="$HOME/Applications" swiftbar
mkdir -p "$HOME/Library/Application Support/SwiftBar/Plugins"
install -m755 extras/swiftbar/doubletake.5s.sh \
  "$HOME/Library/Application Support/SwiftBar/Plugins/doubletake.5s.sh"
defaults write com.ameba.SwiftBar PluginDirectory \
  -string "$HOME/Library/Application Support/SwiftBar/Plugins"
open -a SwiftBar
```

SwiftBar shows a one-time setup window on first launch; dismiss it once and
the plugin (5 s refresh, from the filename suffix) starts rendering.

## Notes

- The plugin locates `doubletake` via `$DOUBLETAKE_BIN`, then `PATH`
  (which it extends with `~/.local/bin` and Homebrew prefixes, since
  GUI-launched processes get a minimal PATH), then the in-tree native build
  at `~/doubletake/bin/native/darwin-arm64/doubletake`.
- The daemon socket is found the same way the daemon chooses it:
  `$DOUBLETAKE_SOCKET`, else `$XDG_RUNTIME_DIR/doubletake.sock`, else
  `$TMPDIR/doubletake.sock`, else `/tmp/doubletake.sock` — first one that
  answers `ctl status`.
- Credential entry uses an `osascript` dialog (menu-bar items cannot take
  text input). Confirmation dialogs inherit the GUI session.
- Logging mirrors the GNOME indicator: `~/.local/state/doubletake/systray.log`,
  verbose behind the menu's Debug logging toggle (shared `systray.debug`
  flag file).
- Screen capture on macOS additionally requires Screen Recording
  permission for the doubletake binary (System Settings > Privacy &
  Security); synthetic/debug flows do not.
