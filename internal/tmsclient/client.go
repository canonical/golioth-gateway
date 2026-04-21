// Package tmsclient provides an HTTP client for the Telemetry Management
// Service (TMS). It handles device registration, which associates a device
// with a user account using the device's session macaroon.
package tmsclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/canonical/connect-agent/internal/config"
)

const registrationPath = "/v1/devices/"

// Client communicates with the Telemetry Management Service.
type Client struct {
	baseURL    string
	httpClient *http.Client
}

// Options configures the TMS HTTP client.
type Options struct {
	// CAFile is the path to a PEM-encoded CA certificate used to verify
	// the TMS server. When empty, the system trust store is used.
	CAFile string

	// Insecure disables TLS certificate verification. Only use this in
	// development and staging environments.
	Insecure bool
}

// New creates a Client that targets the given TMS base URL (e.g.
// "https://tms.example.com").
func New(baseURL string, opts Options) (*Client, error) {
	tlsCfg := &tls.Config{}

	if opts.Insecure {
		tlsCfg.InsecureSkipVerify = true //nolint:gosec // user-requested for staging
	} else if opts.CAFile != "" {
		caPEM, err := os.ReadFile(opts.CAFile)
		if err != nil {
			return nil, fmt.Errorf("reading TMS CA file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("TMS CA file %s contains no valid certificates", opts.CAFile)
		}
		tlsCfg.RootCAs = pool
	}

	transport := &http.Transport{
		TLSClientConfig: tlsCfg,
	}
	return &Client{
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout:   30 * time.Second,
			Transport: transport,
		},
	}, nil
}

// registrationRequest is the JSON body sent to the TMS registration endpoint.
type registrationRequest struct {
	Macaroon string `json:"macaroon"`
	Email    string `json:"email"`
}

// RegistrationResponse is the JSON body returned on successful registration.
type RegistrationResponse struct {
	DeviceID  string `json:"device-id"`
	AccountID string `json:"account-id"`
	StartTime string `json:"start-time"`
}

// decodeRegisterResponse interprets the TMS HTTP response for a registration
// request.
func decodeRegisterResponse(statusCode int, body []byte) (*RegistrationResponse, error) {
	switch statusCode {
	case http.StatusOK:
		var res RegistrationResponse
		if err := json.Unmarshal(body, &res); err != nil {
			return nil, fmt.Errorf("decoding registration response: %w", err)
		}
		return &res, nil

	case http.StatusConflict:
		// Device is already registered — not an error. Parse the response
		// to extract the account ID assigned during the original registration.
		var res RegistrationResponse
		if err := json.Unmarshal(body, &res); err != nil {
			return nil, fmt.Errorf("decoding conflict response: %w", err)
		}
		return &res, nil

	default:
		return nil, fmt.Errorf("TMS returned status %d: %s", statusCode, string(body))
	}
}

// Register associates a device with a user account on the TMS. The macaroon
// is the device session macaroon obtained from snapd, and email identifies the
// user account.
//
// A 409 Conflict response (device already registered) is not treated as an
// error; the method returns (response, nil) in that case.
func (c *Client) Register(ctx context.Context, macaroon, email string) (*RegistrationResponse, error) {
	payload, err := json.Marshal(registrationRequest{
		Macaroon: macaroon,
		Email:    email,
	})
	if err != nil {
		return nil, fmt.Errorf("marshaling registration request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+registrationPath, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("building registration request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("sending registration request: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading registration response: %w", err)
	}

	return decodeRegisterResponse(resp.StatusCode, body)
}

// RegisterDevice registers the device with the TMS and returns the account ID
// assigned by the TMS. When the device was already registered (409 Conflict)
// the account ID from the TMS response is returned. The caller is
// responsible for persisting a newly returned account ID.
func (c *Client) RegisterDevice(ctx context.Context, logger *slog.Logger, macaroon, email, existingAccountID string) (string, error) {
	logger.Info("registering device with TMS",
		"tms_url", c.baseURL,
		"email", email)

	res, err := c.Register(ctx, macaroon, email)
	if err != nil {
		return "", err
	}

	logger.Info("device registered with TMS",
		"device_id", res.DeviceID,
		"account_id", res.AccountID)

	return res.AccountID, nil
}

// persistAccountID saves the account ID to disk if it differs from the
// existing value and is non-empty.
func persistAccountID(logger *slog.Logger, newID, existingID string) {
	if newID == "" || newID == existingID {
		return
	}
	if err := config.SaveAccountID(newID); err != nil {
		logger.Warn("failed to persist account ID", "error", err)
	}
}

// EnsureRegistered creates a TMS client, registers the device, persists any
// newly assigned account ID, and returns the account ID to use. It is
// intended to be called once at startup and encapsulates all registration
// logic so that callers (e.g. main) stay free of TMS details.
//
// When cfg.TMSURL is empty the function is a no-op and returns the existing
// cfg.AccountID unchanged.
func EnsureRegistered(ctx context.Context, logger *slog.Logger, cfg config.Config) (string, error) {
	if cfg.TMSURL == "" {
		logger.Warn("MQTT_TMS_URL not set, skipping device registration")
		return cfg.AccountID, nil
	}

	tms, err := New(cfg.TMSURL, Options{
		CAFile:   cfg.TMSCAFile,
		Insecure: cfg.TMSInsecure,
	})
	if err != nil {
		return "", fmt.Errorf("creating TMS client: %w", err)
	}

	accountID, err := tms.RegisterDevice(ctx, logger, cfg.DeviceState.Macaroon, cfg.Email, cfg.AccountID)
	if err != nil {
		return "", fmt.Errorf("device registration failed: %w", err)
	}

	persistAccountID(logger, accountID, cfg.AccountID)

	return accountID, nil
}
