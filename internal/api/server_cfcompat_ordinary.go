package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"

	"github.com/clas/nanoflare/internal/cfcompat"
	"github.com/clas/nanoflare/internal/nanoflare"
)

// Wrangler patches these non-versioned settings after activation. Support tags
// and Worker log settings using the native collection pipeline.
func (s *Server) cfOrdinaryScriptSettings(w http.ResponseWriter, r *http.Request, name string) {
	if !s.cfScopes(w, r, "workers:read", "deployments:write", "secrets:write", "namespaces:dispatch") {
		return
	}
	var input struct {
		Tags          *[]string                      `json:"tags"`
		Logpush       bool                           `json:"logpush"`
		TailConsumers []json.RawMessage              `json:"tail_consumers"`
		Observability *nanoflare.WorkerObservability `json:"observability"`
	}
	if err := cfReadObject(r, &input, "tags", "logpush", "tail_consumers", "observability"); err != nil {
		cfError(w, 422, err.Error())
		return
	}
	if input.Logpush || len(input.TailConsumers) != 0 {
		cfError(w, 422, "logpush and tail consumers must remain disabled")
		return
	}
	app, err := s.cfOrdinaryTarget(r, name)
	if err != nil {
		cfServiceError(w, err)
		return
	}
	if len(r.Header.Values("If-Match")) == 0 && len(r.Header.Values("Idempotency-Key")) == 0 {
		snapshot, found, err := s.service.ManagementUploadForOrg(controlOrgID(r), app.ID, false)
		if err != nil {
			cfServiceError(w, err)
			return
		}
		if found && (input.Tags == nil || slices.Equal(*input.Tags, snapshot.State.Metadata.Tags)) &&
			(input.Observability == nil || reflect.DeepEqual(input.Observability, snapshot.State.Metadata.Observability)) {
			cfJSON(w, s.cfSettings(snapshot))
			return
		}
	}
	s.cfApplyMutation(w, r, app, "script-settings.patch", input, func(snapshot nanoflare.ManagementUpload) (nanoflare.ManagedDeployInput, error) {
		in, err := cfPreservedMutation(snapshot, true)
		if input.Tags != nil {
			if err := cfcompat.ValidateTags(*input.Tags); err != nil {
				return in, err
			}
			in.Metadata.Tags = append([]string{}, (*input.Tags)...)
		}
		if input.Observability != nil {
			in.Metadata.Observability = input.Observability
		}
		in.ConfigurationOnly = true
		return in, err
	}, func(snapshot nanoflare.ManagementUpload) any { return s.cfSettings(snapshot) })
}

// Version upload advances the latest management snapshot, independently of live
// traffic. Activation selects immutable revisions through the native validator
// and its runtime rollback path; it never rebuilds code or resolves secrets.
func (s *Server) cfOrdinaryDeployment(w http.ResponseWriter, r *http.Request, name string) {
	if !s.cfScopes(w, r, "deployments:write", "namespaces:dispatch") {
		return
	}
	if len(r.Header.Values("If-Match")) > 0 || len(r.Header.Values("Idempotency-Key")) > 0 {
		cfError(w, 422, "traffic selection does not accept mutation preconditions")
		return
	}
	var input struct {
		Strategy string `json:"strategy"`
		Versions []struct {
			ID         string `json:"version_id"`
			Percentage int    `json:"percentage"`
		} `json:"versions"`
		Annotations        map[string]string `json:"annotations"`
		CodeUpdateStrategy json.RawMessage   `json:"code_update_strategy"`
	}
	if err := cfReadObject(r, &input, "strategy", "versions", "annotations", "code_update_strategy"); err != nil {
		cfError(w, 422, err.Error())
		return
	}
	if input.Strategy != "percentage" {
		cfError(w, 422, "only percentage deployment strategy is supported")
		return
	}
	message, ok := cfTrafficMessage(input.Annotations)
	if !ok {
		cfError(w, 422, "only a deployment message up to 1024 bytes is supported")
		return
	}
	if input.CodeUpdateStrategy != nil {
		if err := cfcompat.ValidateDefaultCodeUpdateStrategy(input.CodeUpdateStrategy); err != nil {
			cfError(w, 422, err.Error())
			return
		}
	}
	app, err := s.cfOrdinaryTarget(r, name)
	if err != nil {
		cfServiceError(w, err)
		return
	}
	records, err := s.service.WorkerDeploymentsForOrg(controlOrgID(r), app.ID)
	if err != nil {
		cfServiceError(w, err)
		return
	}
	traffic := make([]nanoflare.DeploymentTraffic, 0, len(input.Versions))
	for _, version := range input.Versions {
		revision := cfRevisionID(records, version.ID)
		if revision == "" {
			cfError(w, 404, "Worker version not found")
			return
		}
		traffic = append(traffic, nanoflare.DeploymentTraffic{ID: revision, TrafficPercent: version.Percentage})
	}
	event, err := s.service.SelectManagedTrafficForOrg(controlOrgID(r), app.ID, message, traffic)
	if err != nil {
		cfServiceError(w, err)
		return
	}
	result := cfPublishedDeployment(event)
	result.Current = true
	cfJSON(w, result)
}

// Wrangler probes service metadata before first upload. Report only the native
// ordinary identity and its independently persisted service environments.
func (s *Server) cfOrdinaryService(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != "GET" && r.Method != "DELETE" {
		cfError(w, 404, "unsupported service compatibility route")
		return
	}
	if len(r.Header.Values("X-Nanoflare-Customer-ID")) > 0 {
		cfError(w, 422, "ordinary Workers do not accept customer identity headers")
		return
	}
	scope := "workers:read"
	if r.Method == "DELETE" {
		scope = "workers:write"
	}
	if !s.cfScopes(w, r, scope) {
		return
	}
	app, err := s.cfOrdinaryTarget(r, name)
	if errors.Is(err, nanoflare.ErrAppNotFound) {
		writeJSON(w, 404, cfEnvelope{Errors: []cfAPIError{{Code: 10007, Message: "ordinary Worker not found"}}, Messages: []cfAPIError{}})
		return
	}
	if err != nil {
		cfServiceError(w, err)
		return
	}
	if r.Method == "DELETE" {
		if !r.URL.Query().Has("force") {
			cfError(w, 422, "service deletion requires an explicit force value")
			return
		}
		s.cfDeleteOrdinaryWorker(w, r, app)
		return
	}
	snapshot, found, err := s.service.ManagementUploadForOrg(controlOrgID(r), app.ID, false)
	if err != nil {
		cfServiceError(w, err)
		return
	}
	environments, err := s.service.ServiceEnvironmentsForOrg(controlOrgID(r), app.ID)
	if err != nil {
		cfServiceError(w, err)
		return
	}
	var script any
	if found {
		script = s.cfScriptResult(app, snapshot)
	}
	cfJSON(w, map[string]any{"id": name, "default_environment": map[string]any{"environment": "production", "script": script}, "environments": environments})
}

// cfOrdinaryWorker serves ordinary Worker details and deletion by script name.
func (s *Server) cfOrdinaryWorker(w http.ResponseWriter, r *http.Request, name string) {
	if len(r.Header.Values("X-Nanoflare-Customer-ID")) > 0 {
		cfError(w, 422, "ordinary Workers do not accept customer identity headers")
		return
	}
	scope := "workers:read"
	if r.Method == "DELETE" {
		scope = "workers:write"
	}
	if !s.cfScopes(w, r, scope) {
		return
	}
	app, err := s.service.OrdinaryScriptForOrg(controlOrgID(r), name)
	if errors.Is(err, nanoflare.ErrAppNotFound) {
		writeJSON(w, 404, cfEnvelope{Errors: []cfAPIError{{Code: 10007, Message: "ordinary Worker not found"}}, Messages: []cfAPIError{}})
		return
	}
	if err != nil {
		cfServiceError(w, err)
		return
	}
	if r.Method == "DELETE" {
		s.cfDeleteOrdinaryWorker(w, r, app)
		return
	}
	cfJSON(w, map[string]any{"id": app.ID, "name": name, "subdomain": cfDisabledSubdomain()})
}

func (s *Server) cfDeleteOrdinaryWorker(w http.ResponseWriter, r *http.Request, app nanoflare.App) {
	force := r.URL.Query().Get("force")
	if (r.URL.Query().Has("force") && force != "true" && force != "false") || len(r.Header.Values("Idempotency-Key")) > 0 || len(r.Header.Values("If-Match")) > 0 {
		cfError(w, 422, "ordinary deletion requires a boolean force value and does not accept mutation preconditions")
		return
	}
	deleteWorker := s.service.DeleteUnreferencedAppForOrg
	if force == "true" {
		deleteWorker = s.service.DeleteAppForOrg
	}
	if err := deleteWorker(controlOrgID(r), app.ID); err != nil {
		cfServiceError(w, err)
		return
	}
	cfJSON(w, nil)
}

func (s *Server) cfOrdinaryTailProducers(w http.ResponseWriter, r *http.Request, name string) {
	if len(r.Header.Values("X-Nanoflare-Customer-ID")) > 0 {
		cfError(w, 422, "ordinary Workers do not accept customer identity headers")
		return
	}
	if !s.cfScopes(w, r, "workers:read") {
		return
	}
	if _, err := s.service.OrdinaryScriptForOrg(controlOrgID(r), name); err != nil {
		cfServiceError(w, err)
		return
	}
	// The adapter does not allow these Workers to register tail consumers.
	cfJSON(w, []any{})
}

func cfDisabledSubdomain() map[string]bool {
	return map[string]bool{"enabled": false, "previews_enabled": false}
}

// Ordinary uploads use account-scoped script identity rather than namespace
// membership. The shared upload path preserves native publication/retry rules.
func (s *Server) cfOrdinaryScript(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(r.Header.Values("X-Nanoflare-Customer-ID")) > 0 {
		cfError(w, 422, "ordinary Workers do not accept customer identity headers")
		return
	}
	if len(parts) == 1 && r.Method == "DELETE" {
		s.cfOrdinaryService(w, r, parts[0])
		return
	}
	if len(parts) == 1 && r.Method == "PUT" {
		s.cfUploadWorker(w, r, nanoflare.DispatchNamespace{}, parts[0], true)
		return
	}
	if len(parts) == 2 && parts[1] == "assets-upload-session" && r.Method == "POST" {
		if s.cfScopes(w, r, "workers:write", "deployments:write") {
			s.cfCreateAssetSession(w, r, nanoflare.DispatchNamespace{}, parts[0])
		}
		return
	}
	if len(parts) == 2 && parts[1] == "versions" && r.Method == "POST" {
		s.cfUploadWorker(w, r, nanoflare.DispatchNamespace{}, parts[0], true)
		return
	}
	if len(parts) == 2 && parts[1] == "deployments" && r.Method == "POST" {
		s.cfOrdinaryDeployment(w, r, parts[0])
		return
	}
	if len(parts) == 2 && parts[1] == "script-settings" && r.Method == "PATCH" {
		s.cfOrdinaryScriptSettings(w, r, parts[0])
		return
	}
	if len(parts) == 2 && parts[1] == "references" && r.Method == "GET" {
		if !s.cfScopes(w, r, "workers:read") {
			return
		}
		app, err := s.service.OrdinaryScriptForOrg(controlOrgID(r), parts[0])
		if err != nil {
			cfServiceError(w, err)
			return
		}
		refs, err := s.service.OrdinaryWorkerReferencesForOrg(controlOrgID(r), app.ID)
		if err != nil {
			cfServiceError(w, err)
			return
		}
		services := make([]map[string]string, 0, len(refs.Services))
		for _, script := range refs.Services {
			services = append(services, map[string]string{"script": script})
		}
		cfJSON(w, map[string]any{"services": map[string]any{"incoming": services}, "dispatch_outbounds": refs.DispatchOutbounds})
		return
	}
	if len(parts) >= 2 && parts[1] == "secrets" {
		mutation := (len(parts) == 2 && r.Method == "PUT") || (len(parts) == 3 && r.Method == "DELETE")
		read := (len(parts) == 2 || len(parts) == 3) && r.Method == "GET"
		if !mutation && !read {
			cfError(w, 404, "unsupported ordinary secret route")
			return
		}
		if mutation {
			if !s.cfScopes(w, r, "secrets:write", "deployments:write", "namespaces:dispatch") {
				return
			}
		} else if !s.cfScopes(w, r, "workers:read") {
			return
		}
		app, err := s.cfOrdinaryTarget(r, parts[0])
		if read && len(parts) == 2 && errors.Is(err, nanoflare.ErrAppNotFound) {
			writeJSON(w, 404, cfEnvelope{Errors: []cfAPIError{{Code: 10007, Message: "ordinary Worker not found"}}, Messages: []cfAPIError{}})
			return
		}
		if err != nil {
			cfServiceError(w, err)
			return
		}
		if mutation {
			s.cfMutateScript(w, r, app, parts[1:], true)
			return
		}
		snapshot, found, err := s.service.ManagementUploadForOrg(controlOrgID(r), app.ID, false)
		if err != nil {
			cfServiceError(w, err)
			return
		}
		if !found {
			if read && len(parts) == 2 {
				cfJSON(w, []any{})
				return
			}
			cfError(w, 404, "script has no uploaded revision")
			return
		}
		out := []map[string]string{}
		for _, secret := range snapshot.SecretRefs {
			item := map[string]string{"name": secret.Name, "type": "secret_text"}
			if len(parts) == 3 && parts[2] == secret.Name {
				cfJSON(w, item)
				return
			}
			out = append(out, item)
		}
		if len(parts) == 3 {
			cfServiceError(w, nanoflare.ErrSecretNotFound)
			return
		}
		cfJSON(w, out)
		return
	}
	if len(parts) == 2 && parts[1] == "subdomain" && r.Method == "GET" {
		if !s.cfScopes(w, r, "workers:read") {
			return
		}
		if _, err := s.cfOrdinaryTarget(r, parts[0]); err != nil {
			cfServiceError(w, err)
			return
		}
		cfJSON(w, cfDisabledSubdomain())
		return
	}
	if len(parts) == 2 && parts[1] == "subdomain" && r.Method == "POST" {
		if !s.cfScopes(w, r, "workers:write") {
			return
		}
		if _, err := s.cfOrdinaryTarget(r, parts[0]); err != nil {
			cfServiceError(w, err)
			return
		}
		data, err := cfMutationBody(r)
		var input struct {
			Enabled         *bool `json:"enabled"`
			PreviewsEnabled *bool `json:"previews_enabled"`
		}
		if err != nil || cfcompat.DecodeObject(data, &input, "enabled", "previews_enabled") != nil || input.Enabled == nil || *input.Enabled || (input.PreviewsEnabled != nil && *input.PreviewsEnabled) {
			cfError(w, 422, "only disabled workers.dev and preview URLs are supported; configure native ingress separately")
			return
		}
		cfJSON(w, cfDisabledSubdomain())
		return
	}
	if len(parts) != 2 || (parts[1] != "settings" && parts[1] != "deployments") || r.Method != "GET" {
		cfError(w, 404, "unsupported ordinary Worker compatibility route")
		return
	}
	if !s.cfScopes(w, r, "workers:read") {
		return
	}
	app, err := s.cfOrdinaryTarget(r, parts[0])
	if parts[1] == "deployments" && errors.Is(err, nanoflare.ErrAppNotFound) {
		writeJSON(w, 404, cfEnvelope{Errors: []cfAPIError{{Code: 10007, Message: "ordinary Worker not found"}}, Messages: []cfAPIError{}})
		return
	}
	if err != nil {
		cfServiceError(w, err)
		return
	}
	if parts[1] == "deployments" {
		s.cfOrdinaryDeploymentHistory(w, r, app)
		return
	}
	snapshot, found, err := s.service.ManagementUploadForOrg(controlOrgID(r), app.ID, false)
	if err != nil {
		cfServiceError(w, err)
		return
	}
	if !found {
		cfError(w, 404, "script has no uploaded revision")
		return
	}
	w.Header().Set("ETag", `"`+snapshot.DeploymentID+`"`)
	cfJSON(w, s.cfSettings(snapshot))
}
