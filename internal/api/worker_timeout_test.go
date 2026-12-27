package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/clas/nanoflare/internal/nanoflare"
	"github.com/clas/nanoflare/internal/runtime"
)

func TestWorkerGatewayHeaderTimeout(t *testing.T) {
	s := NewServer(nil)
	if limit := s.Ingress.Client.Transport.(*http.Transport).ResponseHeaderTimeout; limit != 0 {
		t.Fatalf("default header timeout = %v", limit)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer upstream.Close()
	endpoint := runtime.EnsuredWorker{URL: upstream.URL}
	s.Ingress.SetWorkerGatewayResponseHeaderTimeout(50 * time.Millisecond)
	req := httptest.NewRequest("GET", "/slow?secret=value", nil)
	res, err := s.Ingress.WorkerResponse(req, endpoint, "/slow", "", nanoflare.AuthConfig{})
	if err == nil {
		res.Body.Close()
		t.Fatal("expected timeout")
	}
	w := httptest.NewRecorder()
	s.Ingress.WriteWorkerIdentityError(w, err)
	if w.Code != 504 || !strings.Contains(w.Body.String(), "50ms") || strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("response %d %s", w.Code, w.Body)
	}
	ctx, cancel := context.WithCancel(req.Context())
	cancel()
	_, err = s.Ingress.WorkerResponse(req.WithContext(ctx), endpoint, "/slow", "", nanoflare.AuthConfig{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled request: %v", err)
	}
	if s.Ingress.Metrics.Errors.Load() != 2 || s.Ingress.Metrics.Timeouts.Load() != 1 {
		t.Fatal("expected two gateway errors including one header timeout")
	}
}
