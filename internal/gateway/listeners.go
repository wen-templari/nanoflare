package gateway

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"sync"
	"time"
)

type Listeners []*http.Server

// Listen validates TLS and binds both addresses before serving public traffic.
// onError receives unexpected Serve errors from the listener goroutines.
func Listen(handler http.Handler, plain, secure, cert, key string, developmentTLS bool, onError func(error)) (Listeners, error) {
	if plain == "" && secure == "" {
		return nil, errors.New("configure at least one Worker ingress listener")
	}
	var pair tls.Certificate
	if developmentTLS && cert == "" && key == "" && secure != "" {
		var err error
		pair, err = developmentCertificate()
		if err != nil {
			return nil, err
		}
		log.Print("Worker ingress using an ephemeral self-signed development certificate")
	} else if secure != "" || cert != "" || key != "" {
		if secure == "" || cert == "" || key == "" {
			return nil, errors.New("HTTPS ingress requires a listen address, certificate and key")
		}
		var err error
		pair, err = tls.LoadX509KeyPair(cert, key)
		if err != nil {
			return nil, err
		}
	}
	var servers Listeners
	var sockets []net.Listener
	for i, addr := range []string{plain, secure} {
		if addr == "" {
			continue
		}
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			for _, s := range sockets {
				_ = s.Close()
			}
			return nil, err
		}
		srv := &http.Server{Addr: ln.Addr().String(), Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second}
		if i == 1 {
			srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}}
		}
		servers = append(servers, srv)
		sockets = append(sockets, ln)
	}
	for i, srv := range servers {
		log.Printf("Worker ingress listening on %s (TLS=%t)", srv.Addr, srv.TLSConfig != nil)
		go func() {
			var err error
			if srv.TLSConfig != nil {
				err = srv.ServeTLS(sockets[i], "", "")
			} else {
				err = srv.Serve(sockets[i])
			}
			if !errors.Is(err, http.ErrServerClosed) {
				onError(fmt.Errorf("Worker ingress: %w", err))
			}
		}()
	}
	return servers, nil
}

func (l Listeners) Shutdown(ctx context.Context) {
	var wg sync.WaitGroup
	for _, srv := range l {
		wg.Go(func() { _ = srv.Shutdown(ctx) })
	}
	wg.Wait()
}

// developmentCertificate preserves local HTTPS for disposable Compose stacks.
func developmentCertificate() (tls.Certificate, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"localhost", "*.workers.example.test"}, NotBefore: now.Add(-time.Minute), NotAfter: now.AddDate(1, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, pub, priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}, nil
}
