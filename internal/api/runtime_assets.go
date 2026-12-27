package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/clas/nanoflare/internal/gateway"
	"github.com/clas/nanoflare/internal/nanoflare"
)

type RuntimeAssetServer struct {
	service *nanoflare.Service
}

func NewRuntimeAssetServer(service *nanoflare.Service) *RuntimeAssetServer {
	return &RuntimeAssetServer{service: service}
}

func (s *RuntimeAssetServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r, release, ok := beginResourceGrant(w, r, s.service, nanoflare.ExecutionAssets, r.Header.Get("X-Nanoflare-Deployment-ID"))
	if !ok {
		return
	}
	defer release()

	r = authorizeRuntime(w, r, s.service, nanoflare.RuntimeAssets, r.Header.Get("X-Nanoflare-Deployment-ID"))
	if r == nil {
		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, errors.New("unsupported asset operation"))
		return
	}
	requestPath := strings.TrimPrefix(r.URL.EscapedPath(), "/internal/runtime/assets")
	if requestPath == r.URL.EscapedPath() {
		requestPath = r.URL.EscapedPath()
	}
	if requestPath == "" {
		requestPath = "/"
	}
	response, err := s.service.AssetFetchContext(r.Context(), bearerToken(r), strings.TrimSpace(r.Header.Get("X-Nanoflare-Deployment-ID")), requestPath)
	if err != nil {
		writeRuntimeError(w, err)
		return
	}
	gateway.WriteAssetResponse(w, r, response)
}
