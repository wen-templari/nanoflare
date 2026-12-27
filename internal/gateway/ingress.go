package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/clas/nanoflare/internal/nanoflare"
	"github.com/clas/nanoflare/internal/runtime"
	"github.com/clas/nanoflare/internal/workerhttp"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

var gatewayTracer = otel.Tracer("github.com/clas/nanoflare/internal/gateway")

type Metrics struct {
	Requests    atomic.Int64
	Errors      atomic.Int64
	Timeouts    atomic.Int64
	Connections atomic.Int64
	Reused      atomic.Int64
	Idle        atomic.Int64
}

type RuntimeEnsurer interface {
	Ensure(context.Context, nanoflare.ActiveDeployment) (runtime.EnsuredWorker, error)
}

type Service interface {
	WorkerRuntimeDeploymentWithPreferenceContext(context.Context, string, string, string) (nanoflare.ActiveDeployment, bool, bool, error)
	PublicAssetForDeployment(nanoflare.ActiveDeployment, string) (nanoflare.AssetResponse, bool, error)
	BeginDispatchRoot(nanoflare.ActiveDeployment) (string, time.Time, error)
	HoldDispatchRoot(string, func())
	EndDispatchRoot(string, bool)
}

type Dependencies struct {
	Service                   Service
	Runtime                   RuntimeEnsurer
	Access                    func(*http.Request, string, string, string) (nanoflare.WorkerAccessClaims, error)
	Identity                  func(*http.Request, *http.Request, string, string, nanoflare.AuthConfig) error
	Authenticate              func(http.ResponseWriter, *http.Request, http.Header) bool
	Callback                  http.HandlerFunc
	Error                     func(http.ResponseWriter, int, error)
	WorkerError, RuntimeError func(http.ResponseWriter, error)
}

type Ingress struct {
	Dependencies
	Client   *http.Client
	Metrics  Metrics
	requests *prometheus.CounterVec
	latency  *prometheus.HistogramVec
}

func NewIngress(deps Dependencies, registry prometheus.Registerer) *Ingress {
	g := &Ingress{Dependencies: deps, Client: newWorkerGatewayClient(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "nanoflare_ingress_requests_total", Help: "Worker requests by response status."}, []string{"worker_id", "code"}),
		latency:  prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "nanoflare_ingress_request_duration_seconds", Help: "Worker request duration in seconds."}, []string{"worker_id"})}
	registry.MustRegister(g.requests, g.latency)
	return g
}

// SetWorkerGatewayResponseHeaderTimeout must be called before serving requests.
func (s *Ingress) SetWorkerGatewayResponseHeaderTimeout(limit time.Duration) {
	s.Client.Transport.(*http.Transport).ResponseHeaderTimeout = limit
}

func newWorkerGatewayClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	runtime.ConfigureTransport(transport)
	transport.MaxIdleConns = 1024
	transport.MaxIdleConnsPerHost = 128
	transport.MaxConnsPerHost = 128
	transport.IdleConnTimeout = 90 * time.Second
	transport.ResponseHeaderTimeout = 0
	transport.ExpectContinueTimeout = time.Second
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (s *Ingress) ServeInternal(w http.ResponseWriter, r *http.Request) {
	appID, port, p, ok := appGatewayPath(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _, raw, ok := appGatewayPath(r.URL.EscapedPath())
	if !ok {
		raw = p
	}
	s.serve(w, r, appID, port, p, raw, false)
}

func (s *Ingress) serve(w http.ResponseWriter, r *http.Request, appID string, runtimePort int, requestPath, escapedRequestPath string, public bool) {
	parent := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
	ctx, gatewaySpan := gatewayTracer.Start(parent, "worker.gateway", trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(
		attribute.String("http.request.method", r.Method),
	))
	defer gatewaySpan.End()
	r = r.WithContext(ctx)

	gatewaySpan.SetAttributes(attribute.String("nanoflare.worker.id", appID))
	resolveCtx, resolveSpan := gatewayTracer.Start(r.Context(), "worker.resolve_deployment")
	active, runWorkerFirst, ok, err := s.Service.WorkerRuntimeDeploymentWithPreferenceContext(resolveCtx, appID, requestPath, stickyDeploymentID(r, appID))
	if err != nil {
		recordSpanError(resolveSpan, err)
	}
	resolveSpan.SetAttributes(
		attribute.Bool("nanoflare.deployment.found", ok),
		attribute.Bool("nanoflare.worker.run_first", runWorkerFirst),
	)
	resolveSpan.End()
	if err != nil {
		gatewaySpan.SetStatus(codes.Error, err.Error())
		s.WorkerError(w, err)
		return
	}
	if !ok || active.App.IsPrivate() || (public && hostname(r.Host) != active.App.Hostname) {
		gatewaySpan.SetStatus(codes.Error, "worker deployment not found")
		s.WorkerError(w, nanoflare.ErrAppNotFound)
		return
	}
	var identity http.Header
	if _, present := r.Header[http.CanonicalHeaderKey(nanoflare.WorkerAccessHeader)]; present {
		uri := (&url.URL{Path: requestPath, RawPath: escapedRequestPath, RawQuery: r.URL.RawQuery, ForceQuery: r.URL.ForceQuery}).RequestURI()
		claims, err := s.Access(r, hostname(r.Host), r.Method, uri)
		if err != nil || claims.WorkerID != active.App.ID {
			s.Error(w, http.StatusUnauthorized, errors.New("invalid or expired worker access token"))
			return
		}
		identity = make(http.Header)
		identity.Set("X-Nanoflare-Principal-Type", "agent")
		identity.Set("X-Nanoflare-Actor", claims.Actor)
	} else if ProtectedWorkerPath(active.App.Auth, requestPath) {
		identity = make(http.Header)
		if !s.Authenticate(w, r, identity) {
			return
		}
	}
	rootID := ""
	if len(active.Deployment.DispatchNamespaces) > 0 {
		var deadline time.Time
		rootID, deadline, err = s.Service.BeginDispatchRoot(active)
		if err != nil {
			s.RuntimeError(w, err)
			return
		}
		rootContext, cancel := context.WithDeadline(r.Context(), deadline)
		r = r.WithContext(rootContext)
		stop := context.AfterFunc(rootContext, func() { s.Service.EndDispatchRoot(rootID, true) })
		defer func() { stop(); s.Service.EndDispatchRoot(rootID, rootContext.Err() != nil); cancel() }()
		r.Header = r.Header.Clone()
		r.Header.Set("X-Nanoflare-Dispatch-Root", rootID)
	} else {
		r.Header = r.Header.Clone()
		r.Header.Del("X-Nanoflare-Dispatch-Root")
	}
	gatewaySpan.SetAttributes(attribute.String("nanoflare.deployment.id", active.Deployment.ID))
	setStickyDeploymentCookie(w, appID, active.Deployment.ID)
	var fallback *nanoflare.AssetResponse
	if !runWorkerFirst {
		_, assetSpan := gatewayTracer.Start(r.Context(), "worker.asset_lookup")
		response, handled, err := s.Service.PublicAssetForDeployment(active, requestPath)
		if err != nil {
			recordSpanError(assetSpan, err)
		}
		assetSpan.SetAttributes(attribute.Bool("nanoflare.asset.handled", handled))
		assetSpan.End()
		if err != nil {
			gatewaySpan.SetStatus(codes.Error, err.Error())
			s.WorkerError(w, err)
			return
		}
		if handled && response.StatusCode == http.StatusOK {
			_, assetWriteSpan := gatewayTracer.Start(r.Context(), "worker.response_copy")
			WriteAssetResponse(w, r, response)
			assetWriteSpan.End()
			return
		}
		if handled {
			fallback = &response
		}
	}
	endpoint, err := s.ensureWorkerTraced(r, active, runtimePort)
	if err != nil {
		gatewaySpan.SetStatus(codes.Error, err.Error())
		status := http.StatusBadGateway
		var unavailable *runtime.WorkerUnavailableError
		if errors.As(err, &unavailable) {
			status = http.StatusServiceUnavailable
		}
		s.Error(w, status, err)
		return
	}
	if rootID != "" {
		defer s.Service.HoldDispatchRoot(rootID, endpoint.Release)
	} else {
		defer endpoint.Release()
	}
	workerResponse, err := s.forward(r, endpoint, requestPath, escapedRequestPath, active.App.Auth, identity)
	if err != nil {
		gatewaySpan.SetStatus(codes.Error, err.Error())
		s.WriteWorkerIdentityError(w, err)
		return
	}
	defer workerResponse.Body.Close()
	if fallback != nil && workerResponse.StatusCode == http.StatusNotFound {
		WriteAssetResponse(w, r, *fallback)
		return
	}
	writeWorkerResponse(r.Context(), w, workerResponse)
}

func stickyDeploymentID(r *http.Request, appID string) string {
	cookie, err := r.Cookie(stickyDeploymentCookieName(appID))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(cookie.Value)
}

func setStickyDeploymentCookie(w http.ResponseWriter, appID, deploymentID string) {
	http.SetCookie(w, &http.Cookie{
		Name:     stickyDeploymentCookieName(appID),
		Value:    deploymentID,
		Path:     "/",
		MaxAge:   86400,
		SameSite: http.SameSiteLaxMode,
	})
}

func stickyDeploymentCookieName(appID string) string {
	return "nf_deployment_" + appID
}

func appGatewayPath(requestPath string) (string, int, string, bool) {
	const prefix = "/internal/http/workers/"
	if !strings.HasPrefix(requestPath, prefix) {
		return "", 0, "", false
	}
	trimmed := strings.TrimPrefix(requestPath, prefix)
	appID, rest, _ := strings.Cut(trimmed, "/")
	if appID == "" {
		return "", 0, "", false
	}
	port := 0
	if value, remainder, ok := strings.Cut(rest, "/"); ok {
		if parsed, err := strconv.Atoi(value); err == nil {
			port = parsed
			rest = remainder
		}
	}
	if rest == "" {
		return appID, port, "/", true
	}
	return appID, port, "/" + rest, true
}

func WriteAssetResponse(w http.ResponseWriter, r *http.Request, response nanoflare.AssetResponse) {
	if response.ContentType != "" {
		w.Header().Set("Content-Type", response.ContentType)
	}
	w.WriteHeader(response.StatusCode)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(response.Body)
}

func (s *Ingress) ensureWorker(r *http.Request, active nanoflare.ActiveDeployment, runtimePort int) (runtime.EnsuredWorker, error) {
	if runtimePort != 0 && s.Runtime == nil {
		return runtime.EnsuredWorker{Port: runtimePort, Release: func() {}}, nil
	}
	if s.Runtime == nil {
		if active.Deployment.Port == 0 {
			return runtime.EnsuredWorker{}, nanoflare.ErrAppNotFound
		}
		return runtime.EnsuredWorker{Port: active.Deployment.Port, Release: func() {}}, nil
	}
	return s.Runtime.Ensure(r.Context(), active)
}

func (s *Ingress) ensureWorkerTraced(r *http.Request, active nanoflare.ActiveDeployment, runtimePort int) (runtime.EnsuredWorker, error) {
	ctx, span := gatewayTracer.Start(r.Context(), "worker.runtime_ensure", trace.WithAttributes(
		attribute.Bool("nanoflare.runtime.explicit_port", runtimePort != 0),
	))
	endpoint, err := s.ensureWorker(r.WithContext(ctx), active, runtimePort)
	if err != nil {
		recordSpanError(span, err)
	} else {
		span.SetAttributes(
			attribute.Bool("nanoflare.runtime.unix_socket", endpoint.SocketPath != ""),
		)
	}
	span.End()
	return endpoint, err
}

func (s *Ingress) WorkerResponse(r *http.Request, endpoint runtime.EnsuredWorker, requestPath, escapedRequestPath string, auth nanoflare.AuthConfig) (*http.Response, error) {
	return s.forward(r, endpoint, requestPath, escapedRequestPath, auth, nil)
}

func (s *Ingress) forward(r *http.Request, endpoint runtime.EnsuredWorker, requestPath, escapedRequestPath string, auth nanoflare.AuthConfig, identity http.Header) (*http.Response, error) {
	ctx, span := gatewayTracer.Start(r.Context(), "worker.upstream_ttfb", trace.WithAttributes(
		attribute.Bool("nanoflare.runtime.unix_socket", endpoint.SocketPath != ""),
	))
	defer span.End()
	target := &url.URL{
		Scheme:     "http",
		Host:       "127.0.0.1:" + strconv.Itoa(endpoint.Port),
		Path:       requestPath,
		RawPath:    escapedRequestPath,
		RawQuery:   r.URL.RawQuery,
		ForceQuery: r.URL.ForceQuery,
	}
	if endpoint.SocketPath != "" {
		target.Host = runtime.SocketHost(endpoint.SocketPath)
	}
	if endpoint.URL != "" {
		base, err := url.Parse(endpoint.URL)
		if err != nil {
			return nil, err
		}
		target.Scheme, target.Host = base.Scheme, base.Host
		target.Path = base.Path + requestPath
		if escapedRequestPath != "" {
			target.RawPath = base.EscapedPath() + escapedRequestPath
		}
	}
	request, err := http.NewRequestWithContext(ctx, r.Method, target.String(), r.Body)
	if err != nil {
		recordSpanError(span, err)
		return nil, err
	}
	s.Metrics.Requests.Add(1)
	var getConnAt time.Time
	clientTrace := &httptrace.ClientTrace{
		GetConn: func(string) {
			getConnAt = time.Now()
		},
		GotConn: func(info httptrace.GotConnInfo) {
			s.Metrics.Connections.Add(1)
			if info.Reused {
				s.Metrics.Reused.Add(1)
			}
			if info.WasIdle {
				s.Metrics.Idle.Add(1)
			}
			attributes := []attribute.KeyValue{
				attribute.Bool("network.connection.reused", info.Reused),
				attribute.Bool("network.connection.was_idle", info.WasIdle),
			}
			if !getConnAt.IsZero() {
				attributes = append(attributes, attribute.Float64("network.connection.wait_ms", float64(time.Since(getConnAt))/float64(time.Millisecond)))
			}
			span.AddEvent("connection.acquired", trace.WithAttributes(attributes...))
		},
		GotFirstResponseByte: func() { span.AddEvent("first_response_byte") },
	}
	request = request.WithContext(httptrace.WithClientTrace(request.Context(), clientTrace))
	request.Header = r.Header.Clone()
	for name := range request.Header {
		if strings.HasPrefix(strings.ToLower(name), "x-nanoflare-") &&
			!strings.EqualFold(name, "X-Nanoflare-Dispatch-Root") {
			delete(request.Header, name)
		}
	}
	if identity != nil {
		for name, values := range identity {
			request.Header[name] = values
		}
	} else if err := s.Identity(request, r, requestPath, escapedRequestPath, auth); err != nil {
		return nil, err
	}
	for name, values := range endpoint.Headers {
		request.Header[name] = append([]string(nil), values...)
	}
	if endpoint.Token != "" {
		request.Header.Set("X-Nanoflare-Runner-Token", endpoint.Token)
	}
	request.Host = r.Host
	otel.GetTextMapPropagator().Inject(request.Context(), propagation.HeaderCarrier(request.Header))
	response, err := s.Client.Do(request)
	if err != nil {
		s.Metrics.Errors.Add(1)
		if transport, ok := s.Client.Transport.(*http.Transport); ok {
			err = workerhttp.Classify(err, "Worker gateway", transport.ResponseHeaderTimeout)
			if _, ok := err.(*workerhttp.HeaderTimeout); ok {
				s.Metrics.Timeouts.Add(1)
			}
		}
		recordSpanError(span, err)
		return nil, err
	}
	span.SetAttributes(attribute.Int("http.response.status_code", response.StatusCode))
	return response, nil
}

func writeWorkerResponse(ctx context.Context, w http.ResponseWriter, response *http.Response) {
	_, span := gatewayTracer.Start(ctx, "worker.response_copy")
	defer span.End()
	if response.StatusCode == http.StatusSwitchingProtocols {
		upstream, ok := response.Body.(io.ReadWriteCloser)
		hijacker, canHijack := w.(http.Hijacker)
		if !ok || !canHijack {
			http.Error(w, "WebSocket upgrade unavailable", http.StatusBadGateway)
			return
		}
		conn, buffered, err := hijacker.Hijack()
		if err != nil {
			recordSpanError(span, err)
			return
		}
		defer conn.Close()
		if _, err := fmt.Fprintf(buffered, "HTTP/1.1 101 Switching Protocols\r\n"); err != nil {
			recordSpanError(span, err)
			return
		}
		if err := response.Header.Write(buffered); err != nil {
			recordSpanError(span, err)
			return
		}
		if _, err := buffered.WriteString("\r\n"); err != nil {
			recordSpanError(span, err)
			return
		}
		if err := buffered.Flush(); err != nil {
			recordSpanError(span, err)
			return
		}
		done := make(chan struct{})
		go func() { io.Copy(upstream, buffered); upstream.Close(); close(done) }()
		io.Copy(conn, upstream)
		conn.Close()
		<-done
		return
	}
	for key, values := range response.Header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	written, err := io.Copy(flushingResponseWriter{w}, response.Body)
	span.SetAttributes(attribute.Int64("http.response.body.size", written))
	if err != nil {
		recordSpanError(span, err)
		// Headers may already have been sent. Closing the HTTP stream is the
		// only way to keep a truncated Worker body from appearing successful.
		panic(http.ErrAbortHandler)
	}
}

type flushingResponseWriter struct{ http.ResponseWriter }

func (w flushingResponseWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
	return n, err
}

func recordSpanError(span trace.Span, err error) {
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
}

var ErrWorkerIdentityUnavailable = errors.New("worker identity temporarily unavailable")

func (s *Ingress) WriteWorkerIdentityError(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	var timeout *workerhttp.HeaderTimeout
	if errors.As(err, &timeout) {
		status = http.StatusGatewayTimeout
	} else if errors.Is(err, ErrWorkerIdentityUnavailable) {
		status = http.StatusServiceUnavailable
	}
	s.Error(w, status, err)
}

// ProtectedWorkerPath matches exact paths, subtree wildcards and the root policy.
func ProtectedWorkerPath(auth nanoflare.AuthConfig, path string) bool {
	for _, route := range auth.ProtectedRoutes {
		if route == "/" || strings.HasSuffix(route, "/*") {
			if strings.HasPrefix(path, strings.TrimSuffix(route, "*")) {
				return true
			}
		} else if path == route {
			return true
		}
	}
	return false
}
