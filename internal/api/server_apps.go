package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/clas/nanoflare/internal/deployupload"
	"github.com/clas/nanoflare/internal/gateway"
	"github.com/clas/nanoflare/internal/nanoflare"
	"github.com/clas/nanoflare/internal/runtime"
)

func (s *Server) registerAppRoutes() {
	base := "/v1/organizations/{orgID}/workers"
	s.mux.HandleFunc("GET "+base, s.listApps)
	s.mux.HandleFunc("GET "+base+"/analytics", s.organizationWorkerTraffic)
	s.mux.HandleFunc("POST "+base, s.createApp)
	s.mux.HandleFunc("PATCH "+base+"/{workerID}", s.updateApp)
	s.mux.HandleFunc("DELETE "+base+"/{workerID}", s.deleteApp)
	s.mux.HandleFunc("GET "+base+"/{workerID}", s.workerDetail)
	s.mux.HandleFunc("GET "+base+"/{workerID}/files", s.workerFiles)
	s.mux.HandleFunc("POST "+base+"/{workerID}/access-token", s.issueWorkerAccessToken)
	s.mux.HandleFunc("GET "+base+"/{workerID}/active-bindings", s.activeWorkerBindings)
	s.mux.HandleFunc("GET "+base+"/{workerID}/environments", s.workerServiceEnvironments)
	s.mux.HandleFunc("GET "+base+"/{workerID}/output", s.workerOutput)
	s.mux.HandleFunc("GET "+base+"/{workerID}/analytics", s.workerTraffic)
	s.mux.HandleFunc("GET "+base+"/{workerID}/deployments", s.workerDeployments)
	s.mux.HandleFunc("PUT "+base+"/{workerID}/deployment-traffic", s.setWorkerDeploymentTraffic)
	s.mux.HandleFunc("POST "+base+"/{workerID}/deployments", s.deploy)
	s.mux.HandleFunc("PUT "+base+"/{workerID}/vars", s.updateVars)
	s.mux.HandleFunc("PUT "+base+"/{workerID}/dispatch-bindings", s.updateDispatchBindings)
	s.mux.HandleFunc("GET "+base+"/{workerID}/secrets", s.listSecrets)
	s.mux.HandleFunc("PUT "+base+"/{workerID}/secrets/{name}", s.putSecret)
	s.mux.HandleFunc("DELETE "+base+"/{workerID}/secrets/{name}", s.deleteSecret)
	s.mux.HandleFunc("/internal/http/workers/", s.Ingress.ServeInternal)
}

func (s *Server) workerDeployments(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "workers:read") {
		return
	}
	deployments, err := s.service.WorkerDeploymentsForOrg(controlOrgID(r), r.PathValue("workerID"))
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, deployments)
}

type deploymentTrafficRequest struct {
	Deployments []nanoflare.DeploymentTraffic `json:"deployments"`
}

func (s *Server) setWorkerDeploymentTraffic(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "deployments:write") {
		return
	}
	var input deploymentTrafficRequest
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	deployments, err := s.service.SetDeploymentTrafficForOrg(controlOrgID(r), r.PathValue("workerID"), input.Deployments)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, nanoflare.ErrAppNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, deployments)
}

func (s *Server) workerDetail(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "workers:read") {
		return
	}
	detail, err := s.service.WorkerDetailForOrg(controlOrgID(r), r.PathValue("workerID"))
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	if reader, ok := s.runtime.(runtime.RuntimeStatusReader); ok {
		// Runtime observations must not hide persisted management data if the
		// runner itself is unreachable.
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		statuses, statusErr := reader.RuntimeStatuses(ctx, detail.App.ID)
		if statusErr == nil {
			detail.Runtime = statuses
		}
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) workerFiles(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "workers:read") {
		return
	}
	files, err := s.service.WorkerFilesForOrg(controlOrgID(r), r.PathValue("workerID"))
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, files)
}

func (s *Server) workerOutput(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "workers:read") {
		return
	}
	query, err := workerOutputQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	output, err := s.service.WorkerOutputQueryForOrg(r.Context(), controlOrgID(r), r.PathValue("workerID"), query)
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, output)
}

func workerOutputQuery(r *http.Request) (nanoflare.WorkerOutputQuery, error) {
	values := r.URL.Query()
	for name := range values {
		switch name {
		case "deployment_id", "level", "q", "limit", "since", "until":
		default:
			return nanoflare.WorkerOutputQuery{}, nanoflare.ErrTelemetryQuery
		}
	}
	query := nanoflare.WorkerOutputQuery{DeploymentID: strings.TrimSpace(values.Get("deployment_id")), Level: strings.TrimSpace(values.Get("level")), Text: strings.TrimSpace(values.Get("q")), Limit: 500}
	if raw := values.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 1000 {
			return query, errors.New("limit must be between 1 and 1000")
		}
		query.Limit = limit
	}
	for _, item := range []struct {
		raw    string
		target *time.Time
	}{{values.Get("since"), &query.Since}, {values.Get("until"), &query.Until}} {
		if item.raw == "" {
			continue
		}
		value, err := time.Parse(time.RFC3339, item.raw)
		if err != nil {
			return query, errors.New("since and until must be RFC3339 timestamps")
		}
		*item.target = value
	}
	return query, nil
}

func (s *Server) workerTraffic(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "workers:read") {
		return
	}
	traffic, err := s.service.WorkerMetricsTimeseriesForOrg(controlOrgID(r), r.PathValue("workerID"))
	if err != nil {
		if errors.Is(err, nanoflare.ErrAppNotFound) {
			writeWorkerError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, nanoflare.WorkerMetricsTimeseries{})
		return
	}
	writeJSON(w, http.StatusOK, traffic)
}

func (s *Server) organizationWorkerTraffic(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "workers:read") {
		return
	}
	traffic, err := s.service.OrganizationWorkerMetricsTimeseries(controlOrgID(r))
	if err != nil {
		writeJSON(w, http.StatusOK, nanoflare.WorkerMetricsTimeseries{})
		return
	}
	writeJSON(w, http.StatusOK, traffic)
}

func (s *Server) listApps(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "workers:read") {
		return
	}
	apps, err := s.service.ListAppsForOrg(controlOrgID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, apps)
}

func (s *Server) createApp(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "workers:write") {
		return
	}
	var input nanoflare.CreateAppInput
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	input.OrgID = controlOrgID(r)
	if access, ok := controlOAuthAccess(r); ok {
		input.OAuthClientID = access.ClientID
	}
	input.CreatedBy = controlActor(r)
	app, err := s.service.CreateApp(input)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, nanoflare.ErrAppExists) {
			status = http.StatusConflict
		}
		if errors.Is(err, nanoflare.ErrUsageLimitExceeded) {
			status = http.StatusPaymentRequired
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusCreated, app)
}

func (s *Server) updateApp(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "workers:write") {
		return
	}
	var input nanoflare.UpdateAppInput
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	app, err := s.service.UpdateAppForOrg(controlOrgID(r), r.PathValue("workerID"), input)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, nanoflare.ErrInvalidAppUpdate) {
			status = http.StatusBadRequest
		}
		if errors.Is(err, nanoflare.ErrAppNotFound) {
			status = http.StatusNotFound
		}
		if errors.Is(err, nanoflare.ErrAppExists) {
			status = http.StatusConflict
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, app)
}

func (s *Server) deleteApp(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "workers:write") {
		return
	}
	if err := s.service.DeleteAppForOrg(controlOrgID(r), r.PathValue("workerID")); err != nil {
		writeWorkerError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deploy(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "deployments:write") {
		return
	}
	defer r.Body.Close()
	input, err := deployupload.Decode(r.Body, r.Header.Get("Content-Type"), s.service.DeploymentLimits())
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, nanoflare.ErrDeploymentTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, err)
		return
	}
	if len(input.DispatchNamespaces) > 0 && !s.requireScope(w, r, "namespaces:dispatch") {
		return
	}
	headerKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if headerKey != "" {
		if input.IdempotencyKey != "" && input.IdempotencyKey != headerKey {
			writeError(w, 400, errors.New("idempotency key header and body differ"))
			return
		}
		input.IdempotencyKey = headerKey
	}
	input.CreatedBy = controlActor(r)
	deployment, err := s.service.DeployForOrg(controlOrgID(r), r.PathValue("workerID"), input)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, nanoflare.ErrDeploymentTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		if errors.Is(err, nanoflare.ErrActiveBindingsChanged) || errors.Is(err, nanoflare.ErrIdempotencyConflict) || errors.Is(err, nanoflare.ErrPublicationFailed) {
			status = http.StatusConflict
		}
		if errors.Is(err, nanoflare.ErrAppNotFound) {
			status = http.StatusNotFound
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, http.StatusCreated, deployment)
}

func (s *Server) listSecrets(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "secrets:write") {
		return
	}
	secrets, err := s.service.ListSecretsForOrg(controlOrgID(r), r.PathValue("workerID"))
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, secrets)
}

func (s *Server) putSecret(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "secrets:write") {
		return
	}
	var input nanoflare.PutSecretInput
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.service.PutSecretForOrg(controlOrgID(r), r.PathValue("workerID"), r.PathValue("name"), input.Value); err != nil {
		writeWorkerError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteSecret(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "secrets:write") {
		return
	}
	if err := s.service.DeleteSecretForOrg(controlOrgID(r), r.PathValue("workerID"), r.PathValue("name")); err != nil {
		writeWorkerError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) activeWorkerBindings(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "workers:read") {
		return
	}
	bindings, err := s.service.ActiveWorkerBindingsForOrg(controlOrgID(r), r.PathValue("workerID"))
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, bindings)
}

func (s *Server) workerServiceEnvironments(w http.ResponseWriter, r *http.Request) {
	if !s.requireScope(w, r, "workers:read") {
		return
	}
	items, err := s.service.ServiceEnvironmentsForOrg(controlOrgID(r), r.PathValue("workerID"))
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) workerIdentity(request, r *http.Request, requestPath, escapedRequestPath string, auth nanoflare.AuthConfig) error {
	if r.Header.Get(nanoflare.WorkerAccessHeader) != "" {
		uri := (&url.URL{Path: requestPath, RawPath: escapedRequestPath, RawQuery: r.URL.RawQuery, ForceQuery: r.URL.ForceQuery}).RequestURI()
		claims, err := s.workerAccess(r, r.Host, r.Method, uri)
		if err != nil {
			return err
		}
		request.Header.Set("X-Nanoflare-Principal-Type", "agent")
		request.Header.Set("X-Nanoflare-Actor", claims.Actor)
	} else if token := strings.TrimSpace(bearerToken(r)); token != "" {
		if identity, _, err := s.userInfoForRequest(r.Context(), token); err == nil && identity.Valid {
			request.Header.Set("X-Nanoflare-User-JWT", token)
			request.Header.Set("X-Nanoflare-User-Email", identity.Email)
		}
	} else if browser, ok := s.auth.(BrowserAuthenticator); ok {
		identity, token, valid, err := browser.LookupSession(r)
		if err != nil && gateway.ProtectedWorkerPath(auth, requestPath) {
			return gateway.ErrWorkerIdentityUnavailable
		}
		if valid {
			request.Header.Set("X-Nanoflare-User-JWT", token)
			request.Header.Set("X-Nanoflare-User-Email", identity.Email)
		}
	}
	return nil
}
