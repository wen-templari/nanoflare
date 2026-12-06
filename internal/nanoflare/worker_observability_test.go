package nanoflare

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkerObservabilitySamplesEntireOrdinaryExecutions(t *testing.T) {
	store := NewStore()
	service := NewService(store, &recordingWriter{})
	app, err := service.CreateApp(CreateAppInput{Name: "sampled", Hostname: "sampled.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	rate := 0.5
	deployment, err := service.Deploy(app.ID, DeployInput{
		Files:             []WorkerFile{{Path: "worker.js", Content: "export default {}"}},
		Format:            "modules",
		CompatibilityDate: "2025-01-01",
		Observability:     &WorkerObservability{HeadSamplingRate: &rate},
	})
	if err != nil {
		t.Fatal(err)
	}
	id, err := service.RegisterExecution(ActiveDeployment{App: app, Deployment: deployment}, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for range 25 {
		lease, err := service.Executions().Admit(id)
		if err != nil {
			t.Fatal(err)
		}
		_, first, firstErr := service.ProcessRuntimeLog(ctx, lease.Token(), "info", "first")
		_, second, secondErr := service.ProcessRuntimeLog(ctx, lease.Token(), "info", "second")
		lease.Release()
		if firstErr != nil || secondErr != nil || first != second {
			t.Fatalf("one invocation must make one sample decision: first %t %v, second %t %v", first, firstErr, second, secondErr)
		}
	}

	token := RuntimeCapability(ActiveDeployment{App: app, Deployment: deployment}, RuntimeLogs, "")
	lines, err := service.ProcessRuntimeLogEvent(ctx, token, []RuntimeLogMessage{{"info", "first"}, {"info", "second"}})
	if err != nil || len(lines) == 1 {
		t.Fatalf("legacy tail event split unexpectedly: %v %v", lines, err)
	}
	if err = service.SetTelemetryPolicy(TelemetryPolicy{Enabled: false, SamplePercent: 100}); err != nil {
		t.Fatal(err)
	}
	lines, err = service.ProcessRuntimeLogEvent(ctx, token, []RuntimeLogMessage{{"info", "disabled"}})
	if err != nil || len(lines) > 0 {
		t.Fatalf("operator disabled capture: %v %v", lines, err)
	}
}

func TestWorkerSourceMapsArePrivateAndRemapLoggedErrors(t *testing.T) {
	store := NewStore()
	service := NewService(store, &recordingWriter{})
	app, err := service.CreateApp(CreateAppInput{Name: "mapped", Hostname: "mapped.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	raw := `{"version":3,"sources":["src/worker.ts"],"sourcesContent":["private source text"],"names":[],"mappings":"AAGY"}`
	input := DeployInput{
		Files:             []WorkerFile{{Path: "nested/worker.js", Content: "export default {}"}},
		SourceMaps:        map[string]string{"nested/worker.js": raw},
		Format:            "modules",
		CompatibilityDate: "2025-01-01",
	}
	deployment, err := service.Deploy(app.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := store.GetDeploymentArtifact(app.ID, deployment.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored := artifact.SourceMaps["nested/worker.js"]
	if !strings.Contains(stored, "src/worker.ts") || strings.Contains(stored, "private source text") {
		t.Fatalf("source map was missing or retained source text: %s", stored)
	}
	payload, err := json.Marshal(artifact)
	if err != nil {
		t.Fatal(err)
	}
	var reopened DeploymentArtifact
	if err := json.Unmarshal(payload, &reopened); err != nil || reopened.SourceMaps["nested/worker.js"] != stored {
		t.Fatalf("persisted artifact did not round-trip the private mapping: %v", err)
	}
	for _, value := range []any{deployment, artifact.Manifest()} {
		response, err := json.Marshal(value)
		if err != nil || strings.Contains(string(response), "source_maps") || strings.Contains(string(response), "src/worker.ts") {
			t.Fatalf("public response leaked source map data: %s, %v", response, err)
		}
	}

	token := RuntimeCapability(ActiveDeployment{App: app, Deployment: deployment}, RuntimeLogs, "")
	message := "Error: boom\n    at primary (file:///nested/worker.js:1:2)\n    at secondary (unknown.js:1:2)\n    at nested/worker.js:1:1"
	log, accepted, err := service.ProcessRuntimeLog(context.Background(), token, "error", message)
	expected := "Error: boom\n    at primary (src/worker.ts:4:13)\n    at secondary (unknown.js:1:2)\n    at src/worker.ts:4:13"
	if err != nil || !accepted || log.Message != expected {
		t.Fatalf("unexpected stack report: %q %t %v", log.Message, accepted, err)
	}

	input.SourceMaps["nested/worker.js"] = strings.Replace(raw, "src/worker.ts", "src/changed.ts", 1)
	next, err := service.Deploy(app.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetDeploymentTraffic(app.ID, []DeploymentTraffic{
		{ID: deployment.ID, TrafficPercent: 50}, {ID: next.ID, TrafficPercent: 50},
	}); err != nil {
		t.Fatal(err)
	}
	for _, revision := range []struct {
		deployment Deployment
		source     string
	}{
		{deployment, "src/worker.ts:4:13"},
		{next, "src/changed.ts:4:13"},
	} {
		token := RuntimeCapability(ActiveDeployment{App: app, Deployment: revision.deployment}, RuntimeLogs, "")
		log, accepted, err := service.ProcessRuntimeLog(context.Background(), token, "error", message)
		if err != nil || !accepted || !strings.Contains(log.Message, revision.source) {
			t.Fatalf("revision %s used the wrong mapping: %q %t %v", revision.deployment.ID, log.Message, accepted, err)
		}
	}
}

func TestWorkerObservabilityRejectsUnsupportedSettingsAndInvalidMappings(t *testing.T) {
	for _, settings := range []string{
		`{"head_sampling_rate":-1}`, `{"logs":{"head_sampling_rate":2}}`, `{"traces":{"enabled":true}}`,
	} {
		var value WorkerObservability
		if err := json.Unmarshal([]byte(settings), &value); err == nil {
			t.Fatalf("invalid observability accepted: %s", settings)
		}
	}
	for _, sourceMap := range []string{
		`{"version":3,"sources":[],"mappings":"AAAA"}`, `{"version":3,"sections":[{"offset":{"line":0,"column":0}}]}`,
	} {
		if _, err := prepareWorkerSourceMaps([]WorkerFile{{Path: "worker.js"}}, map[string]string{"worker.js": sourceMap}); err == nil {
			t.Fatalf("invalid source map accepted: %s", sourceMap)
		}
	}
}
