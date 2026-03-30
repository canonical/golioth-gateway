// Package main is the entry point for the telemagent snap daemon.
//
// Telemagent is a telemetry agent that runs as an MQTT bridge between local
// snaps and a remote MQTT broker. It authenticates to the remote broker using
// the device session macaroon read from snapd's state.json file.
package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"log"
	"log/slog"
	"math/big"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/listeners"

	"github.com/canonical/telemagent/internal/config"
	"github.com/canonical/telemagent/internal/hooks"
	"github.com/canonical/telemagent/internal/macaroon"
	mptls "github.com/canonical/telemagent/internal/tlscfg"
	"github.com/canonical/telemagent/internal/utils"
)

func main() {
	sigs := make(chan os.Signal, 1)
	done := make(chan bool, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigs
		done <- true
	}()

	logHandler := slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey && len(groups) == 0 {
				return slog.Attr{}
			}
			return a
		},
	})
	logger := slog.New(logHandler)

	cfg, err := buildConfig(logger)
	if err != nil {
		log.Fatalf("configuration error: %v", err)
	}

	// If no email configured, try to use the brand account.
	if cfg.Email == "" {
		brandAccount, err := utils.GetBrandAccount()
		if err != nil {
			log.Fatalf("could not get brand account: %v", err)
		}
		cfg.Email = brandAccount
	}

	// Verify we can read the macaroon at startup.
	if _, err := macaroon.ReadDeviceSessionMacaroon(""); err != nil {
		logger.Warn("could not read device session macaroon at startup", "error", err, "path", macaroon.DefaultStatePath)
	} else {
		logger.Info("device session macaroon is available", "path", macaroon.DefaultStatePath)
	}

	// Create the local MQTT server.
	server := mochi.New(&mochi.Options{
		Logger:       logger,
		InlineClient: true,
	})

	if err := server.AddHook(new(hooks.Hook), &hooks.HookOptions{
		Server: server,
		Cfg:    *cfg,
	}); err != nil {
		log.Fatal(err)
	}

	tcp := listeners.NewTCP(listeners.Config{
		ID:        "t1",
		Address:   cfg.BrokerPort,
		TLSConfig: cfg.TLSConfig,
	})
	if err := server.AddListener(tcp); err != nil {
		log.Fatal(err)
	}

	go func() {
		if err := server.Serve(); err != nil {
			log.Fatal(err)
		}
	}()

	logger.Info("telemagent started",
		"endpoint", cfg.Endpoint,
		"broker_port", cfg.BrokerPort,
		"email", cfg.Email)

	<-done
	logger.Info("shutting down")
	server.Close()
}

func buildConfig(logger *slog.Logger) (*config.Config, error) {
	cfg := &config.Config{
		Endpoint:   getEnvDefault("MQTT_ENDPOINT", "mqtt://demo.staging:1883"),
		BrokerPort: getEnvDefault("MQTT_BROKER_PORT", ":1885"),
		Email:      getEnvDefault("MQTT_EMAIL", ""),
	}

	tlsCfg, err := buildTLSConfig(logger)
	if err != nil {
		return nil, fmt.Errorf("building TLS config: %w", err)
	}
	cfg.TLSConfig = tlsCfg

	return cfg, nil
}

// defaultCertDir returns a writable directory for generated TLS certificates.
// Inside a snap, $SNAP_DATA is used; otherwise falls back to /etc/ssl/telemagent.
func defaultCertDir() string {
	if d := os.Getenv("SNAP_DATA"); d != "" {
		return filepath.Join(d, "tls")
	}
	return "/etc/ssl/telemagent"
}

// buildTLSConfig loads TLS certificates from environment variables or
// generates self-signed ones when not all paths are provided.
func buildTLSConfig(logger *slog.Logger) (*tls.Config, error) {
	certDir := getEnvDefault("MQTT_CERT_DIR", defaultCertDir())
	certFile := os.Getenv("MQTT_CERT_FILE")
	keyFile := os.Getenv("MQTT_KEY_FILE")
	serverCAFile := os.Getenv("MQTT_SERVER_CA_FILE")

	if certFile == "" || keyFile == "" || serverCAFile == "" {
		var err error
		certFile, serverCAFile, keyFile, err = generateCertificates(certDir)
		if err != nil {
			return nil, fmt.Errorf("generating certificates: %w", err)
		}
	}

	logger.Debug("TLS configuration",
		"cert_file", certFile,
		"key_file", keyFile,
		"server_ca_file", serverCAFile)

	tlsCfg := mptls.Config{
		CertFile:     certFile,
		ServerCAFile: serverCAFile,
		KeyFile:      keyFile,
	}

	return mptls.Load(&tlsCfg)
}

func getEnvDefault(key, defaultVal string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultVal
}

func generateCertificates(outDir string) (certPath, caPath, keyPath string, err error) {
	if err = os.MkdirAll(outDir, 0700); err != nil {
		return
	}

	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return
	}

	caTemplate := x509.Certificate{
		SerialNumber: big.NewInt(2025),
		Subject: pkix.Name{
			Organization: []string{"Local CA"},
			CommonName:   "Local MQTT Root CA",
		},
		NotBefore:             time.Now(),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}

	caCertBytes, err := x509.CreateCertificate(rand.Reader, &caTemplate, &caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		return
	}

	var caCertPEM bytes.Buffer
	pem.Encode(&caCertPEM, &pem.Block{Type: "CERTIFICATE", Bytes: caCertBytes})

	serverKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return
	}

	serverTemplate := x509.Certificate{
		SerialNumber: big.NewInt(2048),
		Subject: pkix.Name{
			Organization: []string{"telemagent"},
			CommonName:   "localhost",
		},
		NotBefore:   time.Now(),
		NotAfter:    time.Now().AddDate(1, 0, 0),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:    []string{"localhost"},
	}

	serverCertBytes, err := x509.CreateCertificate(rand.Reader, &serverTemplate, &caTemplate, &serverKey.PublicKey, caKey)
	if err != nil {
		return
	}

	var serverCertPEM bytes.Buffer
	pem.Encode(&serverCertPEM, &pem.Block{Type: "CERTIFICATE", Bytes: serverCertBytes})

	var serverKeyPEM bytes.Buffer
	pem.Encode(&serverKeyPEM, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(serverKey)})

	caPath = filepath.Join(outDir, "ca.crt")
	certPath = filepath.Join(outDir, "cert.crt")
	keyPath = filepath.Join(outDir, "key.pem")

	if err = os.WriteFile(caPath, caCertPEM.Bytes(), 0644); err != nil {
		return
	}
	if err = os.WriteFile(certPath, serverCertPEM.Bytes(), 0644); err != nil {
		return
	}
	if err = os.WriteFile(keyPath, serverKeyPEM.Bytes(), 0600); err != nil {
		return
	}

	return
}
