# idle-shutdown

A Go daemon that monitors whether [LM Studio](https://lmstudio.ai) has loaded models via its remote API and automatically shuts down the local machine when it becomes idle.

## Overview

The program continuously checks if LM Studio (a local LLM runner) has any models loaded via its OpenAI-compatible API (`/models`). Based on this, it decides whether to keep the device running or initiate a shutdown after an idle period.

### Decision Logic

| Condition | Action |
|---|---|
| Any model has non-empty `loaded_instances` array | Device is **busy** → sleep for minimum remaining TTL, then re-check |
| No models have loaded instances | Device is **idle** → start grace period countdown |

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
└── AGENTS.md       # This file
```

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
| `RemoteAPIBaseURL` | `"https://lms.ne.cogmiolos.eu/api/v1"` | LM Studio remote API endpoint base URL |

### Core Functions

| Function | Purpose |
|---|---|
| `main()` | Main loop: check state → busy/sleep or idle/grace-period/shutdown |
| `checkRemoteAPI(ctx)` | Query remote API and report whether any model has loaded instances; returns `(busy, minTTL, err)` where `minTTL` is the minimum remaining TTL across all loaded instances |
| `listLoadedModels(ctx)` | Query remote API for all models |
| `runShutdown()` | Execute the configured shutdown command with fallback |

### Data Types

```go
type Instance struct {
    ID   string `json:"id"`
    TTL  int64  `json:"remaining_ttl_seconds"`
}

type APIModel struct {
    Key             string     `json:"key"`
    LoadedInstances []Instance `json:"loaded_instances"`
}

type apiModelsResponse struct {
    Models []APIModel `json:"models"`
}
```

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

## Extending

To add new behavior, consider:

1. **New activity sources**: Extend the grace-period loop to monitor other processes or files
2. **Different shutdown actions**: Modify `runShutdown()` for reboot, sleep, or hibernate
3. **Config file support**: Replace package-level vars with a config struct loaded from YAML/JSON
4. **Logging improvements**: Add structured logging or log rotation
