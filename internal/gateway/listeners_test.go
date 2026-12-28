package gateway

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIngressListeners(t *testing.T) {
	onError := func(err error) { t.Error(err) }
	const addr = "127.0.0.1:0"
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	if _, err := Listen(handler, "", addr, "", "", false, onError); err == nil {
		t.Fatal("HTTPS started without a certificate")
	}
	pair, err := developmentCertificate()
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name string, der []byte) string {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: name, Bytes: der}), 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	listeners, err := Listen(handler, addr, addr, write("CERTIFICATE", pair.Certificate[0]), write("PRIVATE KEY", key), false, onError)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer listeners.Shutdown(ctx)
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "localhost"}}}
	defer client.CloseIdleConnections()
	for i, scheme := range []string{"http", "https"} {
		resp, err := client.Get(scheme + "://" + listeners[i].Addr)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 204 {
			t.Fatalf("%s status %d", scheme, resp.StatusCode)
		}
	}
}
