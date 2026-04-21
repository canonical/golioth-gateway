package tmsclient_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/canonical/connect-agent/internal/tmsclient"
)

// makeSelfSignedCA writes a PEM-encoded CA cert to dir and returns its path.
func makeSelfSignedCA(t *testing.T, dir string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generating key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("creating cert: %v", err)
	}
	var buf bytes.Buffer
	_ = pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	path := filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatalf("writing CA file: %v", err)
	}
	return path
}

// --- New ---

func TestNew(t *testing.T) {
	tests := []struct {
		name    string
		opts    tmsclient.Options
		setup   func(t *testing.T) tmsclient.Options
		wantErr bool
	}{
		{"default options", tmsclient.Options{}, nil, false},
		{"insecure", tmsclient.Options{Insecure: true}, nil, false},
		{"valid CA file", tmsclient.Options{}, func(t *testing.T) tmsclient.Options {
			return tmsclient.Options{CAFile: makeSelfSignedCA(t, t.TempDir())}
		}, false},
		{"missing CA file", tmsclient.Options{CAFile: "/nonexistent/ca.crt"}, nil, true},
		{"invalid CA PEM", tmsclient.Options{}, func(t *testing.T) tmsclient.Options {
			d := t.TempDir()
			p := filepath.Join(d, "bad.crt")
			os.WriteFile(p, []byte("not PEM"), 0600) //nolint:errcheck
			return tmsclient.Options{CAFile: p}
		}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := tt.opts
			if tt.setup != nil {
				opts = tt.setup(t)
			}
			_, err := tmsclient.New("https://localhost", opts)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
		})
	}
}

// --- Register ---

func TestRegister(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		want := tmsclient.RegistrationResponse{
			DeviceID: "serial.model.brand", AccountID: "user-42",
			StartTime: "2025-01-01T00:00:00Z",
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				t.Fatalf("method = %s", r.Method)
			}
			if r.URL.Path != "/v1/devices/" {
				t.Fatalf("path = %s", r.URL.Path)
			}
			body, _ := io.ReadAll(r.Body)
			var req struct {
				Macaroon string `json:"macaroon"`
				Email    string `json:"email"`
			}
			if err := json.Unmarshal(body, &req); err != nil {
				t.Fatalf("bad body: %v", err)
			}
			if req.Macaroon != "mac-token" || req.Email != "user@example.com" {
				t.Fatalf("unexpected body: %+v", req)
			}
			json.NewEncoder(w).Encode(want) //nolint:errcheck
		}))
		t.Cleanup(srv.Close)

		c := newTMS(t, srv.URL)
		got, err := c.Register(context.Background(), "mac-token", "user@example.com")
		if err != nil {
			t.Fatalf("Register: %v", err)
		}
		if *got != want {
			t.Fatalf("got %+v, want %+v", *got, want)
		}
	})

	statusTests := []struct {
		name    string
		status  int
		body    string
		wantNil bool
		wantErr bool
	}{
		{"conflict returns parsed response", http.StatusConflict, `{"error":"already exists","device-id":"d","account-id":"acct-123"}`, false, false},
		{"server error", http.StatusInternalServerError, `{"error":"db"}`, false, true},
		{"malformed JSON", http.StatusOK, "not json", false, true},
	}
	for _, tt := range statusTests {
		t.Run(tt.name, func(t *testing.T) {
			srv := tmsStatusServer(t, tt.status, tt.body)
			c := newTMS(t, srv.URL)
			got, err := c.Register(context.Background(), "mac", "e@x.com")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
			if tt.wantNil && got != nil {
				t.Fatalf("expected nil response, got %+v", *got)
			}
		})
	}

	t.Run("network error", func(t *testing.T) {
		c := newTMS(t, "http://127.0.0.1:1")
		if _, err := c.Register(context.Background(), "mac", "e@x.com"); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("cancelled context", func(t *testing.T) {
		srv := tmsStatusServer(t, http.StatusOK, `{"device-id":"d"}`)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		c := newTMS(t, srv.URL)
		if _, err := c.Register(ctx, "mac", "e@x.com"); err == nil {
			t.Fatal("expected error")
		}
	})
}
