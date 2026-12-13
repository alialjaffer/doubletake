# doubletake GNOME Shell indicator

Top-bar control for the doubletake daemon (`doubletake ctl`): connect/disconnect
receivers, per-device volume, mute, credential entry, cast-from-clipboard, and
file logging (`~/.local/state/doubletake/systray.log`, verbose behind the
"Debug logging" menu toggle).

Install (kept in sync with the running copy in
`~/.local/share/gnome-shell/extensions/doubletake@alialjaffer.com/`):

```bash
gnome-extensions pack --force -o /tmp .
gnome-extensions install -f /tmp/doubletake@alialjaffer.com.shell-extension.zip
gnome-extensions enable doubletake@alialjaffer.com
```

GNOME Shell scans extensions only at startup, so a logout/login is required
before a newly installed indicator appears.
