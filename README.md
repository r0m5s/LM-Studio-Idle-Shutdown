# idle-shutdown

A Go daemon that monitors whether [LM Studio](https://lmstudio.ai) has loaded models via its remote API and automatically shuts down the local machine when it becomes idle.

## Overview

The program continuously checks if LM Studio (a local LLM runner) has any models loaded via its OpenAI-compatible API (`/models`). Based on this, it decides whether to keep the device running or initiate a shutdown after an idle period.

### Key Variables

The behavior of the daemon is controlled entirely by these configuration values (defined at the top of `main.go`):

- **`IdleShutdownDelay`** — how long to wait after detecting idle before shutting down (default: 5 min)
- **`GraceCheckInterval`** — how often to re-check the API during the idle grace period (default: 60s)
- **`UnreachableRetryDelay`** — how long to wait when the remote API is unreachable (default: 5 min)
- **`HTTPCheckTimeout`** — timeout for each API request (default: 10s)
- **`ShutdownCommand` / `ShutdownArgs`** — command and arguments used to power off the device
- **`RemoteAPIBaseURL`** — base URL of LM Studio's remote API endpoint

### Idle Shutdown Flow

1. Detect idle state (no loaded model instances)
2. Log imminent shutdown and enter grace period (`IdleShutdownDelay`, default: 5 min)
3. During the grace period, periodically re-check the API every `GraceCheckInterval` (default: 60s):
   - If any model has loaded instances → sleep for its remaining TTL, then exit grace loop
   - If API unreachable → log and wait `UnreachableRetryDelay` (5 min), then retry
4. After grace period exits, verify models are still loaded:
   - If busy → resume normal checking cycle
   - If idle → execute shutdown command
   - If API unreachable → go back to main loop (wait `UnreachableRetryDelay`, then re-check)

## Project Structure

```
.
├── go.mod          # Module definition (idle-shutdown), Go 1.27+
├── main.go         # Main application logic (~130 lines)
├── main_test.go    # Unit tests for checkRemoteAPI
└── README.md       # This file
```

## Installation

### Build

```bash
go build -o idle-shutdown .
```

### Install to user local bin

```bash
mkdir -p ~/.local/bin
cp idle-shutdown ~/.local/bin/idle-shutdown
chmod +x ~/.local/bin/idle-shutdown
```

Ensure `~/.local/bin` is on your `$PATH` (most modern shells handle this automatically).

### Systemd user service

To run the daemon automatically at login, create a systemd user service:

```bash
mkdir -p ~/.config/systemd/user
cat > ~/.config/systemd/user/idle-shutdown.service << 'EOF'
[Unit]
Description=LM Studio Idle Shutdown Daemon
After=default.target

[Service]
Type=simple
ExecStart=%h/.local/bin/idle-shutdown
Restart=on-failure
RestartSec=30
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=default.target
EOF
```

Enable and start the service:

```bash
systemctl --user daemon-reload
systemctl --user enable --now idle-shutdown.service
```

Check status with `systemctl --user status idle-shutdown.service`.

## Key Components

### Configuration Variables (top of `main.go`)

All timing and behavior can be adjusted by modifying these package-level variables/constants:

| Variable | Default | Description |
|---|---|---|
| `HTTPCheckTimeout` | `10s` | Timeout for API requests |
| `IdleShutdownDelay` | `5m` | Idle time before shutdown |
| `GraceCheckInterval` | `60s` | How often to re-check during idle grace period |
| `UnreachableRetryDelay` | `5m` | Wait time when remote API is unreachable (e.g. LM Studio not running) |
| `ShutdownCommand` | `"shutdown"` | Command to run for shutdown |
| `ShutdownArgs` | `["-h", "now"]` | Arguments for shutdown command |
| `RemoteAPIBaseURL` | `"https://{your LM Studio host or Domain}/api/v1"` | LM Studio remote API endpoint base URL |

### Core Functions

| Function | Purpose |
|---|---|
| `main()` | Main loop: check state → busy/sleep or idle/grace-period/shutdown |
| `checkRemoteAPI(ctx)` | Query remote API and report whether any model has loaded instances; returns `(busy, minTTL, err)` where `minTTL` is the minimum remaining TTL across all loaded instances |
| `listLoadedModels(ctx)` | Query remote API for all models |
| `runShutdown()` | Execute the configured shutdown command with fallback |

## Architecture

```
main loop (for {})
    │
    ├── checkRemoteAPI(ctx) ── HTTP GET /models
    │     └── listLoadedModels(ctx)
    │           returns (busy, minTTL, err)
    │                 where minTTL = min(remaining_ttl_seconds) across all loaded instances
    │
    ├── busy? → sleep minTTL → loop
    │
    └── idle? → grace period loop (until deadline)
          ├── every GraceCheckInterval: checkRemoteAPI()
          │     ├── busy? → sleep TTL, break → verify before shutdown
          │     └── unreachable? → wait UnreachableRetryDelay, retry
          └── deadline reached → break → verify before shutdown
                ├── still busy? → continue main loop
                ├── API unreachable? → continue main loop (wait & retry)
                └── idle? → runShutdown()
```

## Testing

Run tests with:

```bash
go test -v ./...
```

### Test Helpers (`main_test.go`)

| Helper | Purpose |
|---|---|
| `stubRemoteServer(t, models)` | Create a mock HTTP server returning specified model list |

### Test Cases

The `TestCheckRemoteAPI` test covers three scenarios:
1. Empty/nil models → idle (`busy=false`)
2. Models with no loaded instances → idle (`busy=false`)
3. One model with loaded instance → busy (`busy=true`)

## Dependencies

- **Standard library only** — no external dependencies
- Requires HTTP client access to LM Studio's remote API endpoint

## Platform Notes

- **Shutdown command**: Defaults to `shutdown -h now`. Adjust `ShutdownCommand` and `ShutdownArgs` for your OS.
- **Permissions**: May require `sudo` depending on how LM Studio runs (fallback to `sudo shutdown -h now` is built in).
- **Remote API**: The program queries a remote endpoint (`RemoteAPIBaseURL`) rather than localhost; configure the URL for your setup. If LM Studio is not running and the API is unreachable, the daemon waits `UnreachableRetryDelay` before retrying instead of shutting down immediately.

### Fedora / KDE Polkit Configuration

On Fedora with KDE (or other systems using polkit), the `shutdown` command may prompt for interactive authentication via PolicyKit. To allow your user to power off without a password, create a polkit rule:

```bash
sudo tee /etc/polkit-1/rules.d/50-youruser-poweroff.rules << 'EOF'
// Allow <youruser> to power off, reboot, halt without interactive auth
polkit.addRule(function(action, subject) {
    if (subject.user == "<youruser>" &&
        (action.id == "org.freedesktop.login1.power-off" ||
         action.id == "org.freedesktop.login1.reboot" ||
         action.id == "org.freedesktop.login1.halt")) {
        return polkit.Result.YES;
    }
});
EOF
```

Replace `<youruser>` with your actual username. After creating the rule, log out and back in (or restart polkit) for it to take effect.

## Extending

To add new behavior, consider:

1. **New activity sources**: Extend the grace-period loop to monitor other processes or files
2. **Different shutdown actions**: Modify `runShutdown()` for reboot, sleep, or hibernate
3. **Config file support**: Replace package-level vars with a config struct loaded from YAML/JSON
4. **Logging improvements**: Add structured logging or log rotation
