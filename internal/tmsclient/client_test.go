package tmsclient_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/canonical/telemagent/internal/tmsclient"
)

func TestRegister_success(t *testing.T) {
	want := tmsclient.RegistrationResponse{
		DeviceID:  "serial123.model-x.brand-a",
		AccountID: "user-42",
		StartTime: "2025-01-01T00:00:00Z",
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("unexpected method %s", r.Method)
		}
		if r.URL.Path != "/v1/devices/" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Fatalf("unexpected content type %s", ct)
		}

		body, _ := io.ReadAll(r.Body)
		var req struct {
			Macaroon string `json:"macaroon"`
			Email    string `json:"email"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatalf("invalid request body: %v", err)
		}
		if req.Macaroon != "mac-token" {
			t.Fatalf("unexpected macaroon %q", req.Macaroon)
		}
		if req.Email != "user@example.com" {
			t.Fatalf("unexpected email %q", req.Email)
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(want) //nolint:errcheck
	}))
	defer srv.Close()

	c, err := tmsclient.New(srv.URL, tmsclient.Options{})
	if err != nil {
		t.Fatalf("tmsclient.New: %v", err)
	}
	got, err := c.Register(context.Background(), "mac-token", "user@example.com")
	if err != nil {
		t.Fatalf("Register returned error: %v", err)
	}
	if got == nil {
		t.Fatal("expected non-nil response")
	}
	if *got != want {
		t.Fatalf("got %+v, want %+v", *got, want)
	}
}

func TestRegister_conflict(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		w.Write([]byte(`{"error":"already exists: device is already registered"}`)) //nolint:errcheck
	}))
	defer srv.Close()

	c, err := tmsclient.New(srv.URL, tmsclient.Options{})
	if err != nil {
		t.Fatalf("tmsclient.New: %v", err)
	}
	got, err := c.Register(context.Background(), "mac-token", "user@example.com")
	if err != nil {
		t.Fatalf("Register returned error: %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil response for conflict, got %+v", *got)
	}
}

func TestRegister_serverError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error":"db down"}`)) //nolint:errcheck
	}))
	defer srv.Close()

	c, err := tmsclient.New(srv.URL, tmsclient.Options{})
	if err != nil {
		t.Fatalf("tmsclient.New: %v", err)
	}
	_, err = c.Register(context.Background(), "mac-token", "user@example.com")
	if err == nil {
		t.Fatal("expected error for 500 response")
	}
}

func TestRegister_networkError(t *testing.T) {
	c, err := tmsclient.New("http://127.0.0.1:1", tmsclient.Options{})
	if err != nil {
		t.Fatalf("tmsclient.New: %v", err)
	}
	_, err = c.Register(context.Background(), "mac-token", "user@example.com")
	if err == nil {
		t.Fatal("expected error for unreachable server")
	}
}

func TestRegister_cancelledContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(tmsclient.RegistrationResponse{}) //nolint:errcheck
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	c, err := tmsclient.New(srv.URL, tmsclient.Options{})
	if err != nil {
		t.Fatalf("tmsclient.New: %v", err)
	}
	_, err = c.Register(ctx, "mac-token", "user@example.com")
	if err == nil {
		t.Fatal("expected error for cancelled context")
	}
}
