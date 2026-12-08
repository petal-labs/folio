# Running Folio as a Background Service

Running `folio serve` as a user background service ensures your local Streamable HTTP daemon (`http://127.0.0.1:9820/mcp`) is always available to Claude Code, Codex, Antigravity, OpenCode, and T3 Code across reboots.

## macOS (`launchd`)

1. Install the binary (for example to `/usr/local/bin/folio`):
   ```bash
   make build && sudo cp folio /usr/local/bin/folio
   ```
2. Copy the plist and update `/usr/local/bin/folio` if your binary is elsewhere (e.g., `~/go/bin/folio`):
   ```bash
   mkdir -p ~/Library/LaunchAgents
   cp contrib/launchd/io.petallabs.folio.plist ~/Library/LaunchAgents/
   launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/io.petallabs.folio.plist
   ```
3. Check status / logs:
   ```bash
   launchctl print gui/$(id -u)/io.petallabs.folio
   tail -f /tmp/folio.stderr.log
   ```
4. Uninstall:
   ```bash
   launchctl bootout gui/$(id -u) ~/Library/LaunchAgents/io.petallabs.folio.plist
   rm ~/Library/LaunchAgents/io.petallabs.folio.plist
   ```

## Linux (`systemd --user`)

1. Install the binary to `~/.local/bin/folio`:
   ```bash
   make build && mkdir -p ~/.local/bin && cp folio ~/.local/bin/folio
   ```
2. Install and start the user unit:
   ```bash
   mkdir -p ~/.config/systemd/user
   cp contrib/systemd/folio.service ~/.config/systemd/user/
   systemctl --user daemon-reload
   systemctl --user enable --now folio.service
   ```
3. Reload auth tokens without restarting (after `folio token create --save`):
   ```bash
   systemctl --user reload folio.service
   ```
4. Check status / logs:
   ```bash
   systemctl --user status folio.service
   journalctl --user -u folio.service -f
   ```
5. Uninstall:
   ```bash
   systemctl --user disable --now folio.service
   rm ~/.config/systemd/user/folio.service
   systemctl --user daemon-reload
   ```
