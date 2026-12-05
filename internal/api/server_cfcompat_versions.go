package api

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/clas/nanoflare/internal/nanoflare"
	"github.com/google/uuid"
)

func cfVersionID(revision string) string {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("nanoflare-version:"+revision)).String()
}

func cfRevisionID(records []nanoflare.ConsoleDeployment, id string) string {
	parsed, _ := uuid.Parse(id)
	for _, record := range records {
		if record.ID == id || (parsed != uuid.Nil && cfVersionID(record.ID) == parsed.String()) {
			return record.ID
		}
	}
	return ""
}

func cfVersionSummary(record nanoflare.ConsoleDeployment, workerAPI bool) map[string]any {
	if workerAPI {
		return map[string]any{
			"id": cfVersionID(record.ID), "nanoflare_revision_id": record.ID, "created_on": record.CreatedAt,
			"compatibility_date": record.CompatibilityDate, "compatibility_flags": record.CompatibilityFlags,
		}
	}
	return map[string]any{
		"id": cfVersionID(record.ID), "nanoflare_revision_id": record.ID,
		"metadata": map[string]any{"created_on": record.CreatedAt, "source": "api"},
	}
}

func (s *Server) cfOrdinaryVersions(w http.ResponseWriter, r *http.Request, name string, suffix []string, workerAPI bool) {
	if len(r.Header.Values("X-Nanoflare-Customer-ID")) != 0 {
		cfError(w, 422, "ordinary Workers do not accept customer identity headers")
		return
	}
	if !s.cfScopes(w, r, "workers:read") {
		return
	}
	app, err := s.service.OrdinaryScriptForOrg(controlOrgID(r), name)
	if err != nil {
		cfServiceError(w, err)
		return
	}
	records, err := s.service.WorkerDeploymentsForOrg(controlOrgID(r), app.ID)
	if err != nil {
		cfServiceError(w, err)
		return
	}
	if len(suffix) == 0 {
		start, end, ok := cfPageBounds(r, len(records), 10)
		if !ok || (r.URL.Query().Has("deployable") && r.URL.Query().Get("deployable") != "true") {
			cfError(w, 422, "invalid version list query")
			return
		}
		items := make([]map[string]any, 0, end-start)
		for _, record := range records[start:end] {
			items = append(items, cfVersionSummary(record, workerAPI))
		}
		if workerAPI {
			cfJSON(w, items)
			return
		}
		cfJSON(w, map[string]any{"items": items})
		return
	}
	revision := cfRevisionID(records, suffix[0])
	if revision == "" {
		cfError(w, 404, "Worker version not found")
		return
	}
	snapshot, err := s.service.ManagementUploadRevisionForOrg(controlOrgID(r), app.ID, revision)
	if err != nil {
		cfServiceError(w, err)
		return
	}
	index := slices.IndexFunc(records, func(record nanoflare.ConsoleDeployment) bool { return record.ID == revision })
	result := cfVersionSummary(records[index], workerAPI)
	bindings := append([]json.RawMessage{}, snapshot.State.Metadata.Bindings...)
	if workerAPI {
		result["bindings"] = bindings
		cfJSON(w, result)
		return
	}
	result["resources"] = map[string]any{
		"bindings":       bindings,
		"script":         map[string]string{"etag": revision},
		"script_runtime": map[string]any{"compatibility_date": snapshot.Deployment.CompatibilityDate, "compatibility_flags": snapshot.Deployment.CompatibilityFlags},
	}
	cfJSON(w, result)
}

type cfDeploymentVersion struct {
	ID         string `json:"version_id"`
	Percentage int    `json:"percentage"`
}

type cfDeployment struct {
	ID          string                `json:"id,omitempty"`
	CreatedOn   time.Time             `json:"created_on"`
	Source      string                `json:"source"`
	Strategy    string                `json:"strategy"`
	Versions    []cfDeploymentVersion `json:"versions"`
	Annotations map[string]string     `json:"annotations,omitempty"`
	Current     bool                  `json:"nanoflare_current_traffic,omitempty"`
}

func cfTrafficProjection(traffic []nanoflare.DeploymentTraffic) []cfDeploymentVersion {
	out := make([]cfDeploymentVersion, 0, len(traffic))
	for _, item := range traffic {
		out = append(out, cfDeploymentVersion{ID: cfVersionID(item.ID), Percentage: item.TrafficPercent})
	}
	slices.SortFunc(out, func(a, b cfDeploymentVersion) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

func cfPublishedDeployment(event nanoflare.Publication) cfDeployment {
	timestamp := event.UpdatedAt
	if timestamp.IsZero() {
		timestamp = event.CreatedAt
	}
	result := cfDeployment{
		ID:        uuid.NewSHA1(uuid.NameSpaceOID, []byte("nanoflare-deployment:"+event.AppID+":"+event.Key)).String(),
		CreatedOn: timestamp, Source: "api", Strategy: "percentage", Versions: cfTrafficProjection(event.TargetTraffic),
	}
	if event.TrafficMessage != "" {
		result.Annotations = map[string]string{"workers/message": event.TrafficMessage}
	}
	return result
}

func (s *Server) cfOrdinaryDeploymentHistory(w http.ResponseWriter, r *http.Request, app nanoflare.App) {
	records, history, err := s.service.WorkerDeploymentHistoryForOrg(controlOrgID(r), app.ID)
	if err != nil {
		cfServiceError(w, err)
		return
	}
	var traffic []nanoflare.DeploymentTraffic
	var currentSince time.Time
	for _, record := range records {
		if record.TrafficPercent > 0 {
			traffic = append(traffic, nanoflare.DeploymentTraffic{ID: record.ID, TrafficPercent: record.TrafficPercent})
			if record.CreatedAt.After(currentSince) {
				currentSince = record.CreatedAt
			}
		}
	}
	results := make([]cfDeployment, 0, len(history)+1)
	for _, event := range history {
		results = append(results, cfPublishedDeployment(event))
	}
	slices.SortFunc(results, func(a, b cfDeployment) int { return b.CreatedOn.Compare(a.CreatedOn) })
	if len(traffic) != 0 {
		current := cfTrafficProjection(traffic)
		if len(results) > 0 && slices.Equal(results[0].Versions, current) {
			results[0].Current = true
		} else {
			results = slices.Insert(results, 0, cfDeployment{CreatedOn: currentSince, Source: "nanoflare", Strategy: "percentage", Versions: current, Current: true})
		}
	}
	for _, key := range []string{"since", "until"} {
		if !r.URL.Query().Has(key) {
			continue
		}
		bound, err := time.Parse(time.RFC3339, r.URL.Query().Get(key))
		if err != nil {
			cfError(w, 422, "invalid deployment history date")
			return
		}
		results = slices.DeleteFunc(results, func(d cfDeployment) bool {
			return (key == "since" && d.CreatedOn.Before(bound)) || (key == "until" && d.CreatedOn.After(bound))
		})
	}
	start, end, ok := cfPageBounds(r, len(results), 10)
	if !ok {
		cfError(w, 422, "invalid deployment history page")
		return
	}
	cfJSON(w, map[string]any{"deployments": results[start:end]})
}

func cfPageBounds(r *http.Request, count, defaultSize int) (start, end int, ok bool) {
	page, size, ok := cfPagination(r, defaultSize)
	if !ok {
		return 0, 0, false
	}
	start = min((page-1)*size, count)
	return start, min(start+size, count), true
}

func cfPagination(r *http.Request, defaultSize int) (page, size int, ok bool) {
	page, size = 1, defaultSize
	for key, target := range map[string]*int{"page": &page, "per_page": &size} {
		if !r.URL.Query().Has(key) {
			continue
		}
		value, err := strconv.Atoi(r.URL.Query().Get(key))
		if err != nil || value < 1 || value > 1_000_000 || (key == "per_page" && value > 100) {
			return 0, 0, false
		}
		*target = value
	}
	return page, size, true
}

func cfTrafficMessage(annotations map[string]string) (string, bool) {
	message, exists := annotations["workers/message"]
	return message, (len(annotations) == 0 || (len(annotations) == 1 && exists)) && len(message) <= 1024
}
