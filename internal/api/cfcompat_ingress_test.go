package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

type cfTraefikIngress struct {
	client  *http.Client
	port    string
	logPath string
}

func startCFTraefikIngress(t *testing.T, executable, controlURL, token string) *cfTraefikIngress {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	check(err)
	certificate := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{"*.workers.example.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, publicKey, privateKey)
	check(err)
	key, err := x509.MarshalPKCS8PrivateKey(privateKey)
	check(err)
	certPath, keyPath := filepath.Join(dir, "ingress.crt"), filepath.Join(dir, "ingress.key")
	encoded := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	check(os.WriteFile(certPath, encoded, 0600))
	check(os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600))
	tlsConfig := filepath.Join(dir, "tls.yaml")
	check(os.WriteFile(tlsConfig, []byte(fmt.Sprintf("tls:\n  certificates:\n    - certFile: %q\n      keyFile: %q\n", certPath, keyPath)), 0600))

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	check(err)
	address := listener.Addr().String()
	_, port, err := net.SplitHostPort(address)
	check(err)
	check(listener.Close())
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, executable,
		"--entrypoints.web.address=127.0.0.1:0", "--entrypoints.websecure.address="+address,
		"--providers.http.endpoint="+controlURL+"/internal/traefik/config",
		"--providers.http.headers.Authorization=Bearer "+token,
		"--providers.http.pollinterval=100ms", "--providers.providersthrottleduration=100ms",
		"--providers.file.filename="+tlsConfig, "--log.level=INFO",
	)
	logPath := filepath.Join(dir, "traefik.log")
	logFile, err := os.Create(logPath)
	check(err)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	err = cmd.Start()
	_ = logFile.Close()
	check(err)
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
	})
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(encoded) {
		t.Fatal("could not trust fixture HTTPS certificate")
	}
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, address)
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &cfTraefikIngress{client: &http.Client{Transport: transport, Timeout: 3 * time.Second}, port: port, logPath: logPath}
}

func (i *cfTraefikIngress) assert(t *testing.T, hostname, path string, wantStatus int, wantBody string) {
	t.Helper()
	if hostname == "" {
		t.Fatal("Worker is missing its assigned hostname")
	}
	url := "https://" + net.JoinHostPort(hostname, i.port) + path
	deadline := time.Now().Add(12 * time.Second)
	var last string
	for {
		response, err := i.client.Get(url)
		if err == nil {
			body, readErr := io.ReadAll(io.LimitReader(response.Body, 64<<10))
			response.Body.Close()
			if readErr == nil && response.StatusCode == wantStatus && (wantStatus != http.StatusOK || string(body) == wantBody) && response.TLS != nil && len(response.TLS.VerifiedChains) != 0 {
				t.Logf("Traefik served %s%s with verified TLS (HTTP %d)", hostname, path, wantStatus)
				return
			}
			last = fmt.Sprintf("HTTP %d, body %q, read error %v", response.StatusCode, body, readErr)
		} else {
			last = err.Error()
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	log, _ := os.ReadFile(i.logPath)
	t.Fatalf("Traefik route %s did not serve HTTP %d: %s\n%s", url, wantStatus, last, log)
}
