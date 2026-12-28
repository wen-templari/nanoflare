package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/clas/nanoflare/internal/nanoflare"
)

const maxJSONBodySize = 10 << 20

func writeRuntimeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, nanoflare.ErrObjectTransferNotFound):
		writeError(w, http.StatusNotFound, err)
		return
	case errors.Is(err, nanoflare.ErrObjectTransferConflict) || errors.Is(err, nanoflare.ErrBucketJobActive):
		writeError(w, http.StatusConflict, err)
		return
	case errors.Is(err, nanoflare.ErrObjectTransferInput):
		writeError(w, http.StatusBadRequest, err)
		return
	case errors.Is(err, nanoflare.ErrObjectUsageRebuilding), errors.Is(err, nanoflare.ErrObjectTransferUnavailable), errors.Is(err, nanoflare.ErrObjectDownloadUnavailable):
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if errors.Is(err, nanoflare.ErrSQLPolicy) || errors.Is(err, nanoflare.ErrInvalidDispatchOptions) {
		writeError(w, 422, err)
		return
	}
	if errors.Is(err, nanoflare.ErrInvocationExpired) {
		writeError(w, 410, err)
		return
	}
	if errors.Is(err, nanoflare.ErrDispatchUnavailable) {
		writeError(w, 503, err)
		return
	}
	if errors.Is(err, nanoflare.ErrDispatchOverloaded) || errors.Is(err, nanoflare.ErrSubrequestLimit) || errors.Is(err, nanoflare.ErrDispatchDepth) {
		writeError(w, 429, err)
		return
	}
	if errors.Is(err, nanoflare.ErrArtifactNotFound) || errors.Is(err, nanoflare.ErrAppNotFound) {
		writeError(w, 404, err)
		return
	}

	if errors.Is(err, nanoflare.ErrRuntimeGrantDenied) || errors.Is(err, nanoflare.ErrNamespaceGrantDenied) {
		writeError(w, http.StatusForbidden, err)
		return
	}
	if errors.Is(err, nanoflare.ErrUsageLimitExceeded) {
		writeError(w, http.StatusPaymentRequired, err)
		return
	}
	if errors.Is(err, nanoflare.ErrInvalidCapability) {
		writeError(w, http.StatusUnauthorized, err)
		return
	}
	if errors.Is(err, nanoflare.ErrKVNamespaceNotFound) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if errors.Is(err, nanoflare.ErrDatabaseNotFound) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if errors.Is(err, nanoflare.ErrObjectStorageBucketNotFound) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeError(w, http.StatusInternalServerError, err)
}

func writeWorkerError(w http.ResponseWriter, err error) {
	if errors.Is(err, nanoflare.ErrObjectUsageRebuilding) {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	if errors.Is(err, nanoflare.ErrObjectTransferConflict) || errors.Is(err, nanoflare.ErrBucketJobActive) {
		writeError(w, http.StatusConflict, err)
		return
	}
	if errors.Is(err, nanoflare.ErrTelemetryQuery) {
		writeError(w, 400, err)
		return
	}
	if errors.Is(err, nanoflare.ErrTelemetryQuota) {
		writeError(w, 429, err)
		return
	}
	if errors.Is(err, nanoflare.ErrArtifactNotFound) {
		writeError(w, 404, err)
		return
	}
	if errors.Is(err, nanoflare.ErrSQLPolicy) || errors.Is(err, nanoflare.ErrDatabaseSizeLimit) {
		writeError(w, 422, err)
		return
	}
	if errors.Is(err, nanoflare.ErrUsageLimitExceeded) {
		writeError(w, http.StatusPaymentRequired, err)
		return
	}
	if errors.Is(err, nanoflare.ErrAppNotFound) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if errors.Is(err, nanoflare.ErrKVNamespaceNotFound) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if errors.Is(err, nanoflare.ErrDatabaseNotFound) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if errors.Is(err, nanoflare.ErrObjectStorageBucketNotFound) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if errors.Is(err, nanoflare.ErrSecretNotFound) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if errors.Is(err, nanoflare.ErrKVNamespaceExists) || errors.Is(err, nanoflare.ErrKVNamespaceInUse) || errors.Is(err, nanoflare.ErrKVNamespaceNotBound) {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if errors.Is(err, nanoflare.ErrDatabaseExists) || errors.Is(err, nanoflare.ErrDatabaseInUse) || errors.Is(err, nanoflare.ErrDatabaseNotBound) {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if errors.Is(err, nanoflare.ErrObjectStorageBucketExists) || errors.Is(err, nanoflare.ErrObjectStorageBucketInUse) || errors.Is(err, nanoflare.ErrObjectStorageBucketNotBound) {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if strings.Contains(err.Error(), "binding") || strings.Contains(err.Error(), "NANOFLARE_SECRET_KEY") || strings.Contains(err.Error(), "secret name is required") {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeError(w, http.StatusInternalServerError, err)
}

func decodeJSON(r *http.Request, target any) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxJSONBodySize))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

func bearerToken(r *http.Request) string {
	value := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(value) < len("Bearer ") || !strings.EqualFold(value[:len("Bearer ")], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(value[len("Bearer "):])
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeCodedError(w, status, err, "")
}

func writeCodedError(w http.ResponseWriter, status int, err error, code string) {
	requestID := w.Header().Get("Request-Id")
	if requestID == "" {
		requestID = newRequestID()
		w.Header().Set("Request-Id", requestID)
	}
	problem := map[string]any{
		"type":     "about:blank",
		"title":    http.StatusText(status),
		"status":   status,
		"detail":   err.Error(),
		"instance": requestID,
	}
	if code != "" {
		problem["code"] = code
	}
	writeJSON(w, status, problem)
}

func newRequestID() string {
	value := make([]byte, 12)
	if _, err := rand.Read(value); err != nil {
		return "request-id-unavailable"
	}
	return hex.EncodeToString(value)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
