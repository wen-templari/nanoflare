package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/clas/nanoflare/internal/config"
	"github.com/clas/nanoflare/internal/dnsresolver"
	"github.com/clas/nanoflare/internal/egress"
	"github.com/clas/nanoflare/internal/nanoflare"
	"github.com/clas/nanoflare/internal/runtimeassets"
	"github.com/clas/nanoflare/internal/workerhttp"
)

type RuntimeDispatchServer struct {
	service  *nanoflare.Service
	objects  *Server
	mux      *http.ServeMux
	outbound http.RoundTripper
	output   RuntimeLogAppender
}

func NewRuntimeDispatchServer(service *nanoflare.Service, objects *Server, transports ...http.RoundTripper) *RuntimeDispatchServer {
	server := &RuntimeDispatchServer{service: service, objects: objects, mux: http.NewServeMux()}
	if len(transports) > 0 && transports[0] != nil {
		server.outbound = transports[0]
	} else {
		server.outbound = defaultDispatchOutbound
	}
	server.mux.HandleFunc("POST /internal/runtime/dispatch/log", server.log)
	server.mux.HandleFunc("/internal/runtime/dispatch/outbound", server.forwardOutbound)
	server.mux.HandleFunc("POST /internal/runtime/dispatch/acquire", server.acquire)
	server.mux.HandleFunc("POST /internal/runtime/dispatch/finish", server.finish)
	server.mux.HandleFunc("POST /internal/runtime/dispatch/outbound-acquire", server.acquireOutbound)
	server.mux.HandleFunc("POST /internal/runtime/dispatch/nested", server.nested)
	server.mux.HandleFunc("POST /internal/runtime/dispatch/target-dispatch", server.targetDispatch)
	server.mux.HandleFunc("POST /internal/runtime/dispatch/start", server.start)
	server.mux.HandleFunc("/internal/runtime/dispatch/effect/{kind}/{binding}/{path...}", server.effect)
	return server
}
func (s *RuntimeDispatchServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}
func (s *RuntimeDispatchServer) acquire(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Script   string                     `json:"script"`
		Binding  string                     `json:"binding"`
		Outbound map[string]json.RawMessage `json:"outbound"`
		Root     string                     `json:"root"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, 400, err)
		return
	}
	if input.Root == "" {
		writeRuntimeError(w, nanoflare.ErrInvocationExpired)
		return
	}
	artifact, err := s.service.AcquireDispatchBinding(r.Context(), bearerToken(r), r.Header.Get("X-Nanoflare-Dispatch-Namespace-ID"), input.Script, input.Root, input.Binding, input.Outbound)
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeDispatchArtifact(w, artifact)
}
func (s *RuntimeDispatchServer) finish(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Lease  string `json:"lease"`
		Cancel bool   `json:"cancel"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, 400, err)
		return
	}
	if err := s.service.FinishDispatch(r.Context(), bearerToken(r), input.Lease, input.Cancel); err != nil {
		writeRuntimeError(w, err)
		return
	}
	w.WriteHeader(204)
}
func (s *RuntimeDispatchServer) effect(w http.ResponseWriter, r *http.Request) {
	kind, binding := r.PathValue("kind"), r.PathValue("binding")
	if kind != "kv" && kind != "db" && kind != "objects" && kind != "assets" {
		writeRuntimeError(w, nanoflare.ErrRuntimeGrantDenied)
		return
	}
	lease := r.Header.Get("X-Nanoflare-Invocation")
	resource, err := s.service.DispatchResource(r.Context(), lease, kind, binding)
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	cost := 1
	// Statement counts come from the trusted decoder, never a caller header.
	if kind == nanoflare.RuntimeDatabase {
		payload, e := io.ReadAll(io.LimitReader(r.Body, maxJSONBodySize+1))
		if e != nil || len(payload) > maxJSONBodySize {
			http.Error(w, "database request too large", 413)
			return
		}
		var query nanoflare.DBQueryRequest
		if e = json.Unmarshal(payload, &query); e != nil {
			writeError(w, 400, e)
			return
		}
		cost = 0
		for _, statement := range query.Statements {
			count, e := nanoflare.InspectSQL(statement.SQL)
			if e != nil {
				writeRuntimeError(w, e)
				return
			}
			cost += count
		}
		if cost < 1 {
			writeRuntimeError(w, nanoflare.ErrSQLPolicy)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(payload))
	}
	if _, err = s.service.DispatchEffect(r.Context(), bearerToken(r), lease, kind, resource, cost); err != nil {
		writeRuntimeError(w, err)
		return
	}
	effectContext, cancel, err := s.service.DispatchEffectContext(r.Context(), lease)
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	defer cancel()
	r = r.Clone(effectContext)
	r.Header = r.Header.Clone()
	r.Header.Set("Authorization", "Bearer "+lease)
	r.URL.RawPath = ""
	switch kind {
	case nanoflare.RuntimeKV:
		r.URL.Path = "/" + r.PathValue("path")
		r.Header.Set("X-Nanoflare-KV-Namespace-ID", resource)
		NewRuntimeKVServer(s.service).ServeHTTP(w, r)
	case nanoflare.RuntimeDatabase:
		r.URL.Path = "/internal/runtime/db"
		r.Header.Set("X-Nanoflare-Database-ID", resource)
		NewRuntimeDBServer(s.service).ServeHTTP(w, r)
	case nanoflare.RuntimeAssets:
		r.URL.Path = "/internal/runtime/assets/" + strings.TrimPrefix(r.PathValue("path"), "/")
		r.Header.Set("X-Nanoflare-Deployment-ID", resource)
		NewRuntimeAssetServer(s.service).ServeHTTP(w, r)
	case nanoflare.RuntimeObjects:
		effectPath := r.PathValue("path")
		transfer := r.Method == "POST" && (effectPath == "internal/runtime/objects/presign-public-download" || effectPath == "internal/runtime/objects/upload-session")
		if !transfer && r.Method != "GET" && r.Method != "HEAD" && r.Method != "PUT" && r.Method != "DELETE" {
			http.Error(w, "unsupported object effect", 405)
			return
		}
		if s.objects == nil {
			http.Error(w, "object runtime unavailable", 503)
			return
		}
		objectPath := strings.TrimPrefix(r.PathValue("path"), "internal/runtime/objects/")
		r.URL.Path = "/internal/runtime/objects/" + strings.TrimPrefix(objectPath, "/")
		r.Body = http.MaxBytesReader(w, r.Body, 10<<20)
		r.Header.Set("X-Nanoflare-Object-Bucket-ID", resource)
		s.objects.mux.ServeHTTP(w, r)
	}
}

func writeDispatchArtifact(w http.ResponseWriter, artifact nanoflare.DispatchArtifact) {
	if artifact.OutboundExecution {
		deployment := artifact.Deployment
		// Intercepted HTTP always runs policy code; its explicit asset binding stays usable.
		deployment.AssetConfig.RunWorkerFirst = nanoflare.RunWorkerFirst{"*"}
		code := config.InstrumentLoaderInvocation(config.SnapshotWorkerCodeForLoader(nanoflare.ActiveDeployment{Deployment: deployment}, config.WorkerdOptions{EgressAddr: "dispatch-broker", DNSAddr: "dispatch-broker"}), nanoflare.ActiveDeployment{Deployment: deployment})
		config.InstallOutboundParameters(&code, artifact.OutboundParameterNames)
		writeJSON(w, 200, struct {
			nanoflare.DispatchArtifact
			Code config.WorkerCodeSnapshot `json:"code"`
		}{artifact, code})
		return
	}
	dynamicEnv := runtimeassets.DynamicEnvModule
	deployment := artifact.Deployment
	writeJSON(w, 200, struct {
		nanoflare.DispatchArtifact
		Wrapper         string `json:"wrapper"`
		RuntimeBindings string `json:"runtime_bindings"`
		DynamicEnv      string `json:"dynamic_env"`
	}{artifact, config.DynamicEntrypoint(deployment), runtimeassets.BindingsModule, dynamicEnv})
}
func (s *RuntimeDispatchServer) nested(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Lease   string `json:"lease"`
		Binding string `json:"binding"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, 400, err)
		return
	}
	artifact, err := s.service.AcquireServiceDispatch(r.Context(), bearerToken(r), input.Lease, input.Binding)
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeDispatchArtifact(w, artifact)
}

func (s *RuntimeDispatchServer) acquireOutbound(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Lease string `json:"lease"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, 400, err)
		return
	}
	artifact, err := s.service.AcquireOutboundDispatch(r.Context(), bearerToken(r), input.Lease)
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeDispatchArtifact(w, artifact)
}

func (s *RuntimeDispatchServer) forwardOutbound(w http.ResponseWriter, r *http.Request) {
	lease := r.Header.Get("X-Nanoflare-Invocation")
	if err := s.service.AuthorizeDirectDispatchOutbound(r.Context(), bearerToken(r), lease); err != nil {
		writeRuntimeError(w, err)
		return
	}
	if _, err := s.service.DispatchEffect(r.Context(), bearerToken(r), lease, nanoflare.RuntimeOutbound, "", 1); err != nil {
		writeRuntimeError(w, err)
		return
	}
	ctx, cancel, err := s.service.DispatchEffectContext(r.Context(), lease)
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	defer cancel()
	target, err := url.Parse(r.Header.Get("X-Nanoflare-Outbound-URL"))
	if err != nil || target == nil || target.Host == "" || target.User != nil || (target.Scheme != "https" && target.Scheme != "http") || r.Method == http.MethodConnect || r.Header.Get("Upgrade") != "" {
		http.Error(w, "unsupported outbound request", 422)
		return
	}
	authorization := r.Header.Get("X-Nanoflare-Outbound-Authorization")
	if dnsresolver.IsDoHRequest(&http.Request{Method: r.Method, URL: target}) {
		principal, e := s.service.AuthorizeRuntime(ctx, lease, nanoflare.RuntimeOutbound, "")
		if e != nil {
			writeRuntimeError(w, e)
			return
		}
		if !principal.App.IsDynamic() {
			ctx = dnsresolver.WithTrustedProfile(ctx, principal.Deployment.DNS.Profile)
		}
	}
	out := r.Clone(ctx)
	out.URL = target
	out.RequestURI = ""
	out.Host = target.Host
	out.Header = r.Header.Clone()
	for name := range out.Header {
		if strings.HasPrefix(strings.ToLower(name), "x-nanoflare-") {
			out.Header.Del(name)
		}
	}
	out.Header.Del("Authorization")
	if authorization != "" {
		out.Header.Set("Authorization", authorization)
	}
	out.Body = http.MaxBytesReader(w, r.Body, 10<<20)
	response, err := s.outbound.RoundTrip(out)
	if err != nil {
		var timeout *workerhttp.HeaderTimeout
		if errors.As(err, &timeout) {
			http.Error(w, timeout.Error(), http.StatusGatewayTimeout)
		} else if errors.Is(err, egress.ErrDestinationDenied) {
			http.Error(w, "outbound destination denied", 403)
		} else {
			http.Error(w, "outbound request failed", 502)
		}
		return
	}
	defer response.Body.Close()
	if response.StatusCode == 101 {
		http.Error(w, "outbound upgrade unavailable", 501)
		return
	}
	for name, values := range response.Header {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	io.Copy(dispatchFlushWriter{w}, response.Body)
}

var defaultDispatchOutbound = func() http.RoundTripper { transport, _ := egress.NewHTTPTransport(egress.Config{}); return transport }()

type dispatchFlushWriter struct{ http.ResponseWriter }

func (w dispatchFlushWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
	return n, err
}

func (s *RuntimeDispatchServer) SetLogOutput(output RuntimeLogAppender) *RuntimeDispatchServer {
	s.output = output
	return s
}
func (s *RuntimeDispatchServer) log(w http.ResponseWriter, r *http.Request) {
	lease := r.Header.Get("X-Nanoflare-Invocation")
	if err := s.service.AuthorizeDispatchTransport(r.Context(), bearerToken(r), lease); err != nil {
		writeRuntimeError(w, err)
		return
	}
	var input struct {
		Level   string `json:"level"`
		Message string `json:"message"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, 400, err)
		return
	}
	line, accepted, err := s.service.ProcessRuntimeLog(r.Context(), lease, input.Level, input.Message)
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	if accepted {
		appendRuntimeLog(s.output, line)
	}
	w.WriteHeader(204)
}

func (s *RuntimeDispatchServer) start(w http.ResponseWriter, r *http.Request) {
	if err := s.service.StartDispatchExecution(r.Context(), bearerToken(r), r.Header.Get("X-Nanoflare-Invocation")); err != nil {
		writeRuntimeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (s *RuntimeDispatchServer) targetDispatch(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Lease    string                     `json:"lease"`
		Binding  string                     `json:"binding"`
		Script   string                     `json:"script"`
		Outbound map[string]json.RawMessage `json:"outbound"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, 400, err)
		return
	}
	artifact, err := s.service.AcquireOutboundNestedDispatch(r.Context(), bearerToken(r), input.Lease, input.Binding, input.Script, input.Outbound)
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeDispatchArtifact(w, artifact)
}
