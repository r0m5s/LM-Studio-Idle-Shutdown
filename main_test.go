package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// stubRemoteServer starts a mock remote API endpoint returning the given model list.
func stubRemoteServer(t *testing.T, models []APIModel) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	mux.HandleFunc("/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		resp := apiModelsResponse{Models: models}
		_ = json.NewEncoder(w).Encode(resp) //nolint:errcheck
	})
	return srv
}

func TestCheckRemoteAPI(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name    string
		models  []APIModel
		busy    bool
		wantTTL time.Duration
	}{
		{
			name: "empty models",
			models: nil,
			busy: false, wantTTL: 0,
		},
		{
			name: "models with no loaded instances",
			models: []APIModel{
				{Key: "model-a", LoadedInstances: []Instance{}},
				{Key: "model-b", LoadedInstances: []Instance{}},
			},
			busy: false, wantTTL: 0,
		},
		{
			name: "one model with loaded instance",
			models: []APIModel{
				{Key: "idle-model", LoadedInstances: []Instance{}},
				{Key: "busy-model", LoadedInstances: []Instance{{ID: "inst-1", TTL: 300}}},
			},
			busy: true, wantTTL: 5 * time.Minute,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := stubRemoteServer(t, tc.models)
			orig := RemoteAPIBaseURL
			// Code appends "/models" to RemoteAPIBaseURL; the stub serves /models.
			RemoteAPIBaseURL = srv.URL
			defer func() { RemoteAPIBaseURL = orig }()

			busy, ttl, err := checkRemoteAPI(ctx)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if busy != tc.busy {
				t.Errorf("busy = %v, want %v", busy, tc.busy)
			}
			if ttl != tc.wantTTL {
				t.Errorf("ttl = %v, want %v", ttl, tc.wantTTL)
			}
		})
	}
}
