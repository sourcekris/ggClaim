# ggClaim

**Good Game Claim** — a pure-Go (`CGO_ENABLED=0`) Windows 11 BubbleTea + LipGloss TUI, CLI, and System Tray app that discovers and claims free games from the **Epic Games Store** and **GOG.com**.

- **Zero extra browser downloads:** Drives your already-installed Windows Chrome, Edge, or Brave via `go-rod` (clean user-mode flags) for claiming and launches completely unmodified zero-CDP Chrome/Edge for interactive login/CAPTCHA completion, all sharing one isolated persistent profile (`%LocalAppData%\ggClaim\browser`).
- **Pure Go, zero CGo:** Native Win32 DPAPI credential vault (`crypt32.dll`), Win32 System Tray (`shell32.dll` / `user32.dll`), Windows Named Pipe IPC (`\\.\pipe\ggclaim-v1`), Windows 11 Toast notifications, and optional HKCU startup (`no admin required`).
- **Human-in-the-loop verification + Epic Games Launcher handoff:** Never attempts to bypass CAPTCHAs. If Epic Games requests a security check (`"One more step"`), `ggClaim` flags it immediately, sends a Windows 11 Toast alert, deep-links straight into your installed **Epic Games Launcher** (`com.epicgames.launcher://store/p/<slug>`), and polls Epic's GraphQL library automatically to mark the game `CLAIMED` once you complete checkout.

## Features

- **Unified `ggez`-style TUI** with full keyboard (`F1`–`F5`, `Tab`, `1`–`5`, `h`/`?` contextual help, `Esc`, `q`) and mouse interaction:
  - **Overview:** Store health summary, filter chips (`All`, `Epic Games`, `GOG.com`), tray daemon countdown, one-key `c` Claim All and `m` Send to Tray.
  - **`F1` Free Games:** Live current & upcoming freebies (Epic public API + GOG giveaway detection), expiration countdowns, claim one (`Enter`), claim all (`a`), dry-run (`d`), visible browser (`v`), open in browser (`o`).
  - **`F2` Accounts:** Browser-first persistent session login (`l`), session verification (`v`), optional **Windows DPAPI** encrypted email/password/RFC 6238 TOTP/Parental PIN vault (`e`), and GOG promotional newsletter auto-unsubscribe (`n`).
  - **`F3` History:** Persistent local archive (`%LocalAppData%\ggClaim\history.json`) with store filter, search (`/`), and timestamped JSON export (`e`).
  - **`F4` Schedule:** Built-in background scheduler (1h–24h cadence with sleep/wake catch-up), Start/Stop/Pause Windows 11 System Tray daemon (`m`/`p`), Start with Windows 11 (`HKCU\...\Run`), Win11 Toast alerts & test button (`t`).
  - **`F5` Live Log:** Real-time timestamped discovery, login, and claim stream synced with the tray daemon + quick screenshots folder shortcut (`s`).

## Build

Requires Go 1.26+ on Windows 11:

```powershell
$env:CGO_ENABLED='0'
go build -trimpath -ldflags="-s -w" -o ggclaim.exe ./cmd/ggclaim
```

## Usage

```powershell
# Launch the BubbleTea TUI (attaches automatically to the Tray daemon if running)
.\ggclaim.exe

# Start the Windows 11 System Tray scheduler daemon in the background (zero console window)
.\ggclaim.exe daemon --detach
.\ggclaim.exe daemon --stop

# Fast read-only check of currently free & upcoming games (no browser launch)
.\ggclaim.exe check
.\ggclaim.exe check --store epic

# Sign in once via isolated Chrome/Edge (cookies persist across restarts)
.\ggclaim.exe login epic
.\ggclaim.exe login gog

# Verify browser, tray daemon, and saved session sign-in status
.\ggclaim.exe status

# Claim currently available free games via CLI
.\ggclaim.exe claim --dry-run --show
.\ggclaim.exe claim --store epic
.\ggclaim.exe claim --store gog

# View or export local claim history
.\ggclaim.exe history
.\ggclaim.exe history --export
```

## Data Paths

All state stays cleanly under `%LocalAppData%\ggClaim\`:
- `config.json` — Scheduler, tray, toast, and GOG newsletter preferences
- `history.json` — Claim history and statuses per storefront/account
- `vault.json` — Optional credentials encrypted via Windows DPAPI (`CryptProtectData`, current user scope)
- `browser\` — Isolated Chrome/Edge persistent user-data profile
- `screenshots\` — Diagnostic screenshots for claims and errors
- `exports\` — Timestamped JSON history exports

## Acknowledgments

- Visual design & Go architecture inspired by [sourcekris/ggez](https://github.com/sourcekris/ggez)
- Epic Games & GOG claiming workflows inspired by [vogler/free-games-claimer](https://github.com/vogler/free-games-claimer)
