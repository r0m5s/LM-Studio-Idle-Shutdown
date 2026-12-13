// Command idle-shutdown monitors whether LM Studio has loaded models via its
// remote API and shuts the local device down when no instances are running.
//
// Logic:
//   - If any model has a non-empty "loaded_instances" array -> busy; re-check
//     after the minimum remaining_ttl_seconds from all loaded instances.
//   - If no model has loaded instances -> idle; sleep IdleShutdownDelay then shut down.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

// -----------------------------------------------------------------------------
// Configuration — tweak these values as needed. All timing lives here so the
// behaviour of the whole program can be adjusted in one place.
// -----------------------------------------------------------------------------

const (
	// HTTPCheckTimeout bounds each request to the OpenAI API.
	HTTPCheckTimeout = 10 * time.Second

	// IdleShutdownDelay is how long the device must stay idle (no loaded model
	// instances) before it is shut down.
	IdleShutdownDelay = 5 * time.Minute

	// ShutdownCommand is the command used to power off the device. It receives
	// no arguments; set it to a full command line (e.g. "sudo shutdown now") if
	// your system requires one.
	ShutdownCommand = "shutdown"

	// GraceCheckInterval is how often to re-check the API during the idle delay
	// before shutting down. If any model has loaded instances at this point, the
	// shutdown is cancelled and normal checking resumes.
	GraceCheckInterval = 60 * time.Second

	// UnreachableRetryDelay is how long to wait when the remote API endpoint
	// cannot be reached during the grace period (e.g. LM Studio is not running).
	UnreachableRetryDelay = 5 * time.Minute
)

var (
	// RemoteAPIBaseURL is the base URL of LM Studio's remote API endpoint. The
	// "/models" path is appended automatically.
	RemoteAPIBaseURL = "https://{your LM Studio IP Address or Domain}/api/v1"

	// ShutdownArgs are passed to ShutdownCommand. Empty means use the default
	// best-effort fallback for the platform.
	ShutdownArgs = []string{"-h", "now"}
)

// APIModel is a single entry from the remote API /models response.
type APIModel struct {
	Key             string     `json:"key"`
	LoadedInstances []Instance `json:"loaded_instances"`
}

// Instance represents a running inference instance for a model.
type Instance struct {
	ID   string `json:"id"`
	TTL  int64  `json:"remaining_ttl_seconds"`
}

// apiModelsResponse mirrors the remote API /models response structure.
type apiModelsResponse struct {
	Models []APIModel `json:"models"`
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("idle-shutdown: ")

	ctx := context.Background()

	for {
		busy, ttl, err := checkRemoteAPI(ctx)
		if err != nil {
			// If we cannot determine state, keep polling instead of acting.
			log.Printf("check failed: %v (retrying in %s)", err, GraceCheckInterval)
			time.Sleep(GraceCheckInterval)
			continue
		}

		if busy {
			log.Printf("model(s) have loaded instances; device busy, re-checking in %s", ttl)
			time.Sleep(ttl)
			continue
		}

		// Device is idle: periodically re-check during the grace period, then shut
		// down if still idle.
		log.Printf("device idle; shutting down in %s (re-checking every %s)", IdleShutdownDelay, GraceCheckInterval)
		deadline := time.Now().Add(IdleShutdownDelay)
		for {
			if time.Until(deadline) <= 0 {
				break
			}

			checkCtx, cancel := context.WithTimeout(ctx, HTTPCheckTimeout)
			_, ttl, err := checkRemoteAPI(checkCtx)
			cancel()

			if err != nil {
				log.Printf("grace-period check failed: %v (retrying in %s)", err, UnreachableRetryDelay)
				time.Sleep(UnreachableRetryDelay)
				continue
			} else if busy {
				log.Printf("model(s) loaded during grace period; cancelling shutdown")
				// Sleep for remaining TTL, then break to verify before shutting down.
				time.Sleep(ttl)
				break
			}

			remaining := time.Until(deadline)
			if remaining < GraceCheckInterval {
				time.Sleep(remaining)
			} else {
				time.Sleep(GraceCheckInterval)
			}
		}

		// After grace period, check if models are still loaded before shutting down.
		checkCtx, cancel := context.WithTimeout(ctx, HTTPCheckTimeout)
		busy, _, err = checkRemoteAPI(checkCtx)
		cancel()
		if err != nil {
			// API unreachable — go back to main loop which will wait
			// UnreachableRetryDelay and retry.
			log.Printf("API unreachable after grace period; resuming checks")
			continue
		}
		if busy {
			log.Printf("model(s) still loaded after grace period; resuming checks")
			continue
		}

		runShutdown()
		return
	}
}

// checkRemoteAPI queries the remote API and reports whether any model has a
// loaded instance. Returns (busy, minTTL) where minTTL is the minimum
// remaining_ttl_seconds across all loaded instances (0 when idle).
func checkRemoteAPI(ctx context.Context) (busy bool, ttl time.Duration, err error) {
	models, err := listLoadedModels(ctx)
	if err != nil {
		return false, 0, err
	}

	var busyKeys []string
	var minTTL int64 = -1
	for _, m := range models {
		if len(m.LoadedInstances) > 0 {
			busyKeys = append(busyKeys, fmt.Sprintf("%s (%d instance(s))", m.Key, len(m.LoadedInstances)))
			for _, inst := range m.LoadedInstances {
				if minTTL < 0 || inst.TTL < minTTL {
					minTTL = inst.TTL
				}
			}
		}
	}

	if len(busyKeys) == 0 {
		log.Printf("no models have loaded instances; treating device as idle")
		return false, 0, nil
	}

	log.Printf("busy: %s", strings.Join(busyKeys, "; "))
	if minTTL < 0 {
		minTTL = 1 // safety fallback
	}
	return true, time.Duration(minTTL) * time.Second, nil
}

// listLoadedModels queries the remote API and returns all models.
func listLoadedModels(ctx context.Context) ([]APIModel, error) {
	reqCtx, cancel := context.WithTimeout(ctx, HTTPCheckTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, RemoteAPIBaseURL+"/models", nil)
	if err != nil {
		return nil, fmt.Errorf("building request: %w", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("querying remote API endpoint: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("remote API returned status %d", resp.StatusCode)
	}

	var mr apiModelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&mr); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}
	return mr.Models, nil
}

// runShutdown executes the configured shutdown command, falling back to a
// platform-appropriate default.
func runShutdown() {
	log.Printf("shutting down device")

	cmd := exec.Command(ShutdownCommand, ShutdownArgs...)
	if err := cmd.Run(); err != nil {
		log.Printf("shutdown command failed (%v); trying fallback", err)
		// Best-effort fallback for Linux.
		_ = exec.Command("sudo", "shutdown", "-h", "now").Run()
	}
}


