package gateway

import (
	"bufio"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/clas/nanoflare/internal/nanoflare"
)

// Routes publishes a complete hostname index after runtime preparation.
// Deployment selection and access policy come from the admitted revision.
type Routes struct {
	hosts atomic.Pointer[map[string]string]
}

func (r *Routes) WriteRoutes(active []nanoflare.ActiveDeployment) error {
	hosts := make(map[string]string, len(active))
	for _, item := range active {
		if !item.App.IsPrivate() && item.App.Hostname != "" {
			hosts[item.App.Hostname] = item.App.ID
		}
	}
	r.hosts.Store(&hosts)
	return nil
}

func (r *Routes) Lookup(host string) string {
	if hosts := r.hosts.Load(); hosts != nil {
		return (*hosts)[hostname(host)]
	}
	return ""
}

func hostname(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// Public accepts only published Worker hosts and the configured OIDC callback.
// Never pass public paths through the management mux or interpret a path as a port.
func (g *Ingress) Public(routes *Routes, callbackHost string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect || !strings.HasPrefix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		for name := range r.Header {
			key := strings.ToLower(name)
			if key == "forwarded" || strings.HasPrefix(key, "x-forwarded-") || key == "x-real-ip" || (strings.HasPrefix(key, "x-nanoflare-") && !strings.EqualFold(name, nanoflare.WorkerAccessHeader)) {
				delete(r.Header, name)
			}
		}
		proto := "http"
		if r.TLS != nil {
			proto = "https"
		}
		r.Header.Set("X-Forwarded-Proto", proto)
		r.Header.Set("X-Forwarded-Host", r.Host)
		r.Header.Set("X-Forwarded-Uri", r.URL.RequestURI())
		r.Header.Set("X-Forwarded-Method", r.Method)
		if ip, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
			r.Header.Set("X-Forwarded-For", ip)
		}
		if callbackHost != "" && hostname(r.Host) == hostname(callbackHost) && r.URL.Path == "/internal/auth/callback" && r.Method == http.MethodGet {
			g.Callback(w, r)
			return
		}
		id := routes.Lookup(r.Host)
		if id == "" {
			http.NotFound(w, r)
			return
		}
		// Prevent a downstream URL parser from resolving dot segments into a protected path.
		if p := r.URL.Path; strings.Contains(p, "\\") || (p != path.Clean(p) && p != path.Clean(p)+"/") {
			http.Error(w, "invalid path", http.StatusBadRequest)
			return
		}
		start := time.Now()
		out := &responseWriter{ResponseWriter: w}
		defer func() {
			if out.status == 0 {
				out.status = http.StatusOK
			}
			g.requests.WithLabelValues(id, strconv.Itoa(out.status)).Inc()
			g.latency.WithLabelValues(id).Observe(time.Since(start).Seconds())
		}()
		g.serve(out, r, id, 0, r.URL.Path, r.URL.RawPath, true)
	})
}

type responseWriter struct {
	http.ResponseWriter
	status int
}

func (w *responseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *responseWriter) WriteHeader(code int) {
	if w.status == 0 && (code >= 200 || code == 101) {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *responseWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(data)
}
func (w *responseWriter) Flush() { _ = http.NewResponseController(w.ResponseWriter).Flush() }
func (w *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil {
		w.status = http.StatusSwitchingProtocols
	}
	return conn, rw, err
}
