package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/clas/nanoflare/internal/nanoflare"
)

type RoutesWriter interface {
	WriteRoutes([]nanoflare.ActiveDeployment) error
}

type Writer struct {
	workerdPath         string
	routes              RoutesWriter
	runtimeAddr         string
	networkAllow        []string
	networkCertificates []string
	egressToken         string
	egressAddr          string
	dnsAddr             string
	dnsProfiles         map[string]bool
	wfpSockets          WFPSocketOptions
	dispatchTimeout     time.Duration
}

func NewWriter(workerdPath string) *Writer {
	return NewRuntimeWriter(workerdPath, nil)
}

// NewRuntimeWriter publishes routes when the daemon owns the runtime.
// A standalone runner only prepares the deployment and its socket.
func NewRuntimeWriter(workerdPath string, routes RoutesWriter) *Writer {
	return &Writer{workerdPath: workerdPath, routes: routes, runtimeAddr: "127.0.0.1:8081", networkAllow: DefaultNetworkAllow()}
}

func (w *Writer) SetNanoflareRuntimeAddr(addr string) {
	w.runtimeAddr = addr
}

func (w *Writer) SetDispatchTimeout(timeout time.Duration) { w.dispatchTimeout = timeout }

func (w *Writer) SetWorkerdEgressAddr(addr string) { w.egressAddr = strings.TrimSpace(addr) }
func (w *Writer) SetWorkerdDNSAddr(addr string)    { w.dnsAddr = strings.TrimSpace(addr) }
func (w *Writer) SetDNSProfiles(profiles []string) { w.dnsProfiles = profileSet(profiles) }

// ValidateRuntime checks configuration before compiling a publication.
func (w *Writer) ValidateRuntime(active []nanoflare.ActiveDeployment) error {
	return validateDNSProfiles(active, w.dnsProfiles)
}

// RuntimeOptions returns a detached snapshot of the runtime compiler options.
func (w *Writer) RuntimeOptions() WorkerdOptions {
	return WorkerdOptions{DispatchTimeout: w.dispatchTimeout, RuntimeAddr: w.runtimeAddr, NetworkAllow: append([]string(nil), w.networkAllow...), NetworkCertificates: append([]string(nil), w.networkCertificates...), EgressAddr: w.egressAddr, EgressToken: w.egressToken, DNSAddr: w.dnsAddr, WFPSockets: w.wfpSockets.clone()}
}

func DefaultNetworkAllow() []string {
	return []string{"public", "10.0.0.0/8"}
}

func ParseNetworkAllow(value string) []string {
	parts := strings.Split(value, ",")
	allow := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			allow = append(allow, part)
		}
	}
	if len(allow) == 0 {
		return DefaultNetworkAllow()
	}
	return allow
}

func (w *Writer) SetNetworkAllow(allow []string) {
	w.networkAllow = normalizedNetworkAllow(allow)
}

func (w *Writer) Write(active []nanoflare.ActiveDeployment) error {
	if err := w.WriteWorkerd(w.workerdPath, active); err != nil {
		return err
	}
	return w.WriteRoutes(active)
}

func (w *Writer) WriteWorkerd(path string, active []nanoflare.ActiveDeployment) error {
	if err := validateDNSProfiles(active, w.dnsProfiles); err != nil {
		return err
	}
	return writeAtomic(path, []byte(WorkerdWithOptions(active, w.RuntimeOptions())))
}

func (w *Writer) WriteRoutes(active []nanoflare.ActiveDeployment) error {
	if w.routes != nil {
		return w.routes.WriteRoutes(active)
	}
	return nil
}

func profileSet(profiles []string) map[string]bool {
	result := make(map[string]bool, len(profiles))
	for _, profile := range profiles {
		result[profile] = true
	}
	return result
}

func validateDNSProfiles(active []nanoflare.ActiveDeployment, profiles map[string]bool) error {
	if len(profiles) == 0 {
		return nil
	}
	for _, item := range active {
		profile := strings.TrimSpace(item.Deployment.DNS.Profile)
		if profile != "" && !profiles[profile] {
			return fmt.Errorf("worker %q selects unknown DNS profile %q", item.App.Name, profile)
		}
	}
	return nil
}

func Workerd(active []nanoflare.ActiveDeployment) string {
	return WorkerdWithRuntimeAddr(active, "127.0.0.1:8081")
}

func WorkerdWithRuntimeAddr(active []nanoflare.ActiveDeployment, runtimeAddr string) string {
	return WorkerdWithOptions(active, WorkerdOptions{RuntimeAddr: runtimeAddr})
}

type WorkerdOptions struct {
	DispatchTimeout     time.Duration
	RuntimeAddr         string
	NetworkAllow        []string
	NetworkCertificates []string
	EgressToken         string
	EgressAddr          string
	DNSAddr             string
	WFPSockets          WFPSocketOptions
}

func WorkerdWithOptions(active []nanoflare.ActiveDeployment, options WorkerdOptions) string {
	active = staticDeployments(active)
	runtimeAddr := strings.TrimSpace(options.RuntimeAddr)
	if runtimeAddr == "" {
		runtimeAddr = "127.0.0.1:8081"
	}
	var out strings.Builder
	out.WriteString("using Workerd = import \"/workerd/workerd.capnp\";\n\n")
	out.WriteString("const config :Workerd.Config = (\n")
	writeOrdinaryEgressExtension(&out, options)
	out.WriteString("  services = [\n")
	writeInternetService(&out, options)
	if egressAddr := strings.TrimSpace(options.EgressAddr); egressAddr != "" {
		fmt.Fprintf(&out, "    (name = \"nanoflare-egress\", external = (address = %s, http = (%s))),\n", capnpQuote(egressAddr), egressHTTP(options))
	}
	writeWFPSocketService(&out, options.WFPSockets)
	out.WriteString(durationTelemetryServices(runtimeAddr, active))
	writeDispatchServices(&out, runtimeAddr, active)
	for _, item := range active {
		fmt.Fprintf(&out, "    (name = %s, worker = .%s),\n", capnpQuote(deploymentServiceName(item)), workerName(deploymentServiceName(item)))
	}
	for _, item := range active {
		if dnsAddr := strings.TrimSpace(options.DNSAddr); dnsAddr != "" && dnsCompatibilityEnabled(item.Deployment) {
			fmt.Fprintf(&out, "    (name = %s, external = (address = %s, http = (injectRequestHeaders = [(name = \"X-Nanoflare-DNS-Profile\", value = %s)]))),\n",
				capnpQuote(dnsServiceName(item)), capnpQuote(dnsAddr), capnpQuote(item.Deployment.DNS.Profile))
		}
		for index, binding := range item.Deployment.KVNamespaces {
			fmt.Fprintf(&out, "    (name = %s, external = (address = %s, http = (injectRequestHeaders = [(name = \"Authorization\", value = %s), (name = \"X-Nanoflare-KV-Namespace-ID\", value = %s)]))),\n",
				capnpQuote(kvServiceName(item, index)), capnpQuote(runtimeAddr), capnpQuote("Bearer "+nanoflare.RuntimeCapability(item, nanoflare.RuntimeKV, binding.ID)), capnpQuote(binding.ID))
		}
		for index, binding := range item.Deployment.Databases {
			fmt.Fprintf(&out, "    (name = %s, external = (address = %s, http = (injectRequestHeaders = [(name = \"Authorization\", value = %s), (name = \"X-Nanoflare-Binding\", value = \"db\"), (name = \"X-Nanoflare-Database-ID\", value = %s)]))),\n",
				capnpQuote(dbServiceName(item, index)), capnpQuote(runtimeAddr), capnpQuote("Bearer "+nanoflare.RuntimeCapability(item, nanoflare.RuntimeDatabase, binding.DatabaseID)), capnpQuote(binding.DatabaseID))
		}
		fmt.Fprintf(&out, "    (name = %s, external = (address = %s, http = (injectRequestHeaders = [(name = \"Authorization\", value = %s), (name = \"X-Nanoflare-Binding\", value = \"assets\"), (name = \"X-Nanoflare-Deployment-ID\", value = %s)]))),\n",
			capnpQuote(assetServiceName(item)), capnpQuote(runtimeAddr), capnpQuote("Bearer "+nanoflare.RuntimeCapability(item, nanoflare.RuntimeAssets, item.Deployment.ID)), capnpQuote(item.Deployment.ID))
		for index, binding := range item.Deployment.ObjectStorageBuckets {
			fmt.Fprintf(&out, "    (name = %s, external = (address = %s, http = (injectRequestHeaders = [(name = \"Authorization\", value = %s), (name = \"X-Nanoflare-Object-Bucket-ID\", value = %s)]))),\n",
				capnpQuote(objectServiceName(item, index)), capnpQuote(runtimeAddr), capnpQuote("Bearer "+nanoflare.RuntimeCapability(item, nanoflare.RuntimeObjects, binding.BucketID)), capnpQuote(binding.BucketID))
		}
	}
	out.WriteString("  ],\n\n  sockets = [\n")
	for _, item := range active {
		if item.App.IsPrivate() && item.SocketPath == "" {
			continue
		}
		address := fmt.Sprintf("*:%d", item.Deployment.Port)
		if item.SocketPath != "" {
			address = "unix:" + item.SocketPath
		}
		fmt.Fprintf(&out, "    (name = %s, address = %s, http = (forwardedProtoHeader = \"X-Forwarded-Proto\"), service = %s),\n",
			capnpQuote(deploymentServiceName(item)), capnpQuote(address), capnpQuote(deploymentServiceName(item)))
	}
	out.WriteString("  ]\n);\n")
	for _, item := range active {
		nodeCompatibility := effectiveNodeCompatibility(item.Deployment)
		dnsEnabled := strings.TrimSpace(options.DNSAddr) != "" && nodeCompatibility.runtime
		fmt.Fprintf(&out, "\nconst %s :Workerd.Worker = (\n", workerName(deploymentServiceName(item)))
		code := SnapshotWorkerCode(item, options)
		writeWorkerSource(&out, code)
		fmt.Fprintf(&out, "  tails = [%s],\n", capnpQuote(telemetryServiceName(item, "tail")))

		if strings.TrimSpace(options.EgressAddr) != "" {
			out.WriteString("  globalOutbound = \"internet\",\n")
		}
		fmt.Fprintf(&out, "  bindings = [%s],\n",
			strings.Join(append(append(workerBindings(item, active, dnsEnabled), ordinaryEgressBindings(options)...), wfpSocketBindings(item, options.WFPSockets)...), ", "))
		fmt.Fprintf(&out, "  compatibilityDate = %s,\n", capnpQuote(code.CompatibilityDate))
		fmt.Fprintf(&out, "  compatibilityFlags = [%s],\n", quotedList(code.CompatibilityFlags))

		out.WriteString(");\n")
	}
	return out.String()
}

// DispatchBroker is an internal RPC export even when the application pins a
// compatibility date before ctx.exports became enabled by default.
func runtimeCompatibilityFlags(deployment nanoflare.Deployment) []string {
	flags := outputIdentityCompatibilityFlags(deployment.CompatibilityFlags)
	if len(deployment.DispatchNamespaces) > 0 {
		for _, required := range []string{"experimental", "enable_abortsignal_rpc"} {
			found := false
			for _, flag := range flags {
				found = found || flag == required
			}
			if !found {
				flags = append(flags, required)
			}
		}
	}
	if len(deployment.DispatchNamespaces) > 0 && deployment.CompatibilityDate < "2025-11-17" {
		found := false
		for _, flag := range flags {
			if flag == "enable_ctx_exports" {
				found = true
			}
		}
		if !found {
			flags = append(flags, "enable_ctx_exports")
		}
	}
	return flags
}

func outputIdentityCompatibilityFlags(flags []string) []string {
	result := append([]string(nil), flags...)
	for _, flag := range result {
		if flag == "nodejs_als" || flag == "nodejs_compat" {
			return result
		}
	}
	return append(result, "nodejs_als")
}

func normalizedNetworkAllow(allow []string) []string {
	normalized := make([]string, 0, len(allow))
	for _, item := range allow {
		item = strings.TrimSpace(item)
		if item != "" {
			normalized = append(normalized, item)
		}
	}
	if len(normalized) == 0 {
		return DefaultNetworkAllow()
	}
	return normalized
}

func quotedList(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		quoted = append(quoted, capnpQuote(value))
	}
	return strings.Join(quoted, ", ")
}

func telemetryServiceName(item nanoflare.ActiveDeployment, kind string) string {
	return "nanoflare-" + kind + "-" + deploymentServiceName(item)
}

func durationTelemetryServices(runtimeAddr string, active []nanoflare.ActiveDeployment) string {
	var out strings.Builder
	for _, item := range active {
		for _, kind := range []string{nanoflare.RuntimeDurations, nanoflare.RuntimeLogs, nanoflare.RuntimeAccess} {
			fmt.Fprintf(&out, "    (name = %s, external = (address = %s, http = (injectRequestHeaders = [(name = \"Authorization\", value = %s)]))),\n", capnpQuote(telemetryServiceName(item, kind)), capnpQuote(runtimeAddr), capnpQuote("Bearer "+nanoflare.RuntimeCapability(item, kind, "")))
		}
		source := `export default { async tail(events, env) {
  await env.COLLECTOR.fetch("http://nanoflare.internal/internal/runtime/logs", {
    method: "POST", headers: {"content-type":"application/json"}, body: JSON.stringify(events)
  });
}};`
		fmt.Fprintf(&out, "    (name = %s, worker = (compatibilityDate = \"2025-01-01\", modules = [(name = \"tail.js\", esModule = %s)], bindings = [(name = \"COLLECTOR\", service = %s)])),\n", capnpQuote(telemetryServiceName(item, "tail")), capnpQuote(source), capnpQuote(telemetryServiceName(item, nanoflare.RuntimeLogs)))
	}
	return out.String()
}

func workerBindings(item nanoflare.ActiveDeployment, active []nanoflare.ActiveDeployment, dnsEnabled bool) []string {
	bindings := make([]string, 0, len(item.Deployment.Vars)+len(item.App.SecretValues)+len(item.Deployment.KVNamespaces)+len(item.Deployment.Databases)+len(item.Deployment.ObjectStorageBuckets)+len(item.Deployment.Services)+3)
	bindings = append(bindings,
		fmt.Sprintf("(name = \"__NANOFLARE_APP_ID\", text = %s)", capnpQuote(item.App.ID)),
		fmt.Sprintf("(name = \"__NANOFLARE_DEPLOYMENT_ID\", text = %s)", capnpQuote(item.Deployment.ID)),
		fmt.Sprintf("(name = \"__NANOFLARE_DURATION_COLLECTOR\", service = %s)", capnpQuote(telemetryServiceName(item, nanoflare.RuntimeDurations))),
	)
	if dnsEnabled {
		bindings = append(bindings, fmt.Sprintf("(name = \"__NANOFLARE_DNS\", service = %s)", capnpQuote(dnsServiceName(item))))
	}
	bindings = append(bindings, fmt.Sprintf("(name = \"__NANOFLARE_ACCESS\", service = %s)", capnpQuote(telemetryServiceName(item, nanoflare.RuntimeAccess))))
	bindings = append(bindings, dispatchWorkerBindings(item)...)
	varNames := make([]string, 0, len(item.Deployment.Vars))
	for name := range item.Deployment.Vars {
		varNames = append(varNames, name)
	}
	sort.Strings(varNames)
	for _, name := range varNames {
		value := item.Deployment.Vars[name]
		if len(value) > 0 && value[0] == '"' {
			var text string
			if err := json.Unmarshal(value, &text); err == nil {
				bindings = append(bindings, fmt.Sprintf("(name = %s, text = %s)", capnpQuote(name), capnpQuote(text)))
				continue
			}
		}
		bindings = append(bindings, fmt.Sprintf("(name = %s, json = %s)", capnpQuote(name), capnpQuote(string(value))))
	}
	secretNames := make([]string, 0, len(item.App.SecretValues))
	for name := range item.App.SecretValues {
		secretNames = append(secretNames, name)
	}
	sort.Strings(secretNames)
	for _, name := range secretNames {
		value := item.App.SecretValues[name]
		bindings = append(bindings, fmt.Sprintf("(name = %s, text = %s)", capnpQuote(name), capnpQuote(value)))
	}
	for index, binding := range item.Deployment.KVNamespaces {
		bindings = append(bindings, fmt.Sprintf("(name = %s, kvNamespace = %s)", capnpQuote(binding.Binding), capnpQuote(kvServiceName(item, index))))
	}
	for index, binding := range item.Deployment.Databases {
		bindings = append(bindings, fmt.Sprintf("(name = %s, service = %s)", capnpQuote(binding.Binding), capnpQuote(dbServiceName(item, index))))
	}
	bindings = append(bindings, fmt.Sprintf("(name = %s, service = %s)", capnpQuote(assetBindingName(item.Deployment.AssetConfig)), capnpQuote(assetServiceName(item))))
	for index, binding := range item.Deployment.ObjectStorageBuckets {
		bindings = append(bindings, fmt.Sprintf("(name = %s, service = %s)", capnpQuote(binding.Binding), capnpQuote(objectServiceName(item, index))))
	}
	for _, binding := range item.Deployment.Services {
		if target, ok := activeServiceBinding(active, item.App, binding); ok {
			bindings = append(bindings, fmt.Sprintf("(name = %s, service = %s)", capnpQuote(binding.Binding), capnpQuote(deploymentServiceName(target))))
		}
	}
	return bindings
}

func activeServiceBinding(active []nanoflare.ActiveDeployment, source nanoflare.App, binding nanoflare.ServiceBinding) (nanoflare.ActiveDeployment, bool) {
	var found nanoflare.ActiveDeployment
	id := ""
	for _, item := range active {
		match := binding.WorkerID != "" && item.App.ID == binding.WorkerID
		if binding.WorkerID == "" {
			match = item.App.Platform == nil && item.App.Name == binding.Service
		}
		if !match || !nanoflare.ServiceTargetAllowed(source, item.App) {
			continue
		}
		if id != "" && id != item.App.ID {
			return nanoflare.ActiveDeployment{}, false
		}
		if id == "" {
			found = item
			id = item.App.ID
		}
	}
	return found, id != ""
}

func writeWorkerSource(out *strings.Builder, code WorkerCodeSnapshot) {
	out.WriteString("  modules = [\n")
	for _, name := range code.moduleOrder {
		module := code.Modules[name]
		if module.Wasm != nil {
			fmt.Fprintf(out, "    (name = %s, wasm = 0x\"%x\"),\n", capnpQuote(name), module.Wasm)
		} else {
			fmt.Fprintf(out, "    (name = %s, esModule = %s),\n", capnpQuote(name), capnpQuote(code.Modules[name].JS))
		}
	}
	out.WriteString("  ],\n")
}

const (
	nodeCompatibilityDefaultDate   = "2026-08-04"
	nodeCompatibilityV2ImpliedDate = "2024-09-23"
)

type nodeCompatibility struct {
	runtime bool
	v2      bool
}

// effectiveNodeCompatibility mirrors Cloudflare's date and flag rules. The
// disable flags win here so Nanoflare never injects a shim that depends on a
// Node runtime API the deployment explicitly disabled.
func effectiveNodeCompatibility(deployment nanoflare.Deployment) nodeCompatibility {
	flags := make(map[string]bool, len(deployment.CompatibilityFlags))
	for _, flag := range deployment.CompatibilityFlags {
		flags[flag] = true
	}

	runtimeEnabled := deployment.CompatibilityDate >= nodeCompatibilityDefaultDate || flags["nodejs_compat"]
	if flags["no_nodejs_compat"] {
		runtimeEnabled = false
	}

	v2Enabled := deployment.CompatibilityDate >= nodeCompatibilityDefaultDate || flags["nodejs_compat_v2"]
	if deployment.CompatibilityDate >= nodeCompatibilityV2ImpliedDate && flags["nodejs_compat"] {
		v2Enabled = true
	}
	if flags["no_nodejs_compat_v2"] {
		v2Enabled = false
	}

	return nodeCompatibility{runtime: runtimeEnabled, v2: v2Enabled}
}

func dnsCompatibilityEnabled(deployment nanoflare.Deployment) bool {
	return effectiveNodeCompatibility(deployment).runtime
}

func workerEntrypointModule(deployment nanoflare.Deployment) bool {
	if deploymentFormat(deployment) != "modules" {
		return false
	}
	for _, file := range deployment.Files {
		if file.Path == deployment.Entrypoint {
			return regexp.MustCompile(`(?m)export\s+default\s+class\b`).MatchString(file.Content)
		}
	}
	return false
}

func workerEntrypointInstrumentationWrapper(entrypoint, assetBinding string, dbBindings []nanoflare.DatabaseBinding, objectBindings []nanoflare.ObjectStorageBucketBinding) string {
	return fmt.Sprintf(`import userWorker from %s;
export * from %s;
import { wrapEnv } from "nanoflare-internal:runtime-bindings";
const assetBindingName = %s;
const dbBindingNames = %s;
const objectBindingNames = %s;

function withOutputIdentity(_env, callback) { return callback(); }

function recordRuntimeDuration(env, ctx, startedAt, outcome) {
  const durationMs = Math.max(1, Date.now() - startedAt);
  ctx?.waitUntil?.(env.__NANOFLARE_DURATION_COLLECTOR.fetch("http://nanoflare.internal/internal/runtime/durations", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify([{
      scriptName: env.__NANOFLARE_APP_ID,
      eventTimestamp: Date.now(),
      durationMs,
      outcome,
    }]),
  }));
}

for (const name of Object.getOwnPropertyNames(userWorker.prototype)) {
  if (name === "constructor") continue;
  const original = Object.getOwnPropertyDescriptor(userWorker.prototype, name).value;
  if (typeof original !== "function") continue;
  Object.defineProperty(userWorker.prototype, name, {
    configurable: true,
    writable: true,
    value: function (...args) {
      const env = this.env;
      const ctx = this.ctx;
      return withOutputIdentity(env, () => {
        const startedAt = Date.now();
        try {
          const result = original.apply(this, args);
          if (result && typeof result.then === "function") {
            return result.then(
              (value) => {
                recordRuntimeDuration(env, ctx, startedAt, "ok");
                return value;
              },
              (error) => {
                recordRuntimeDuration(env, ctx, startedAt, "exception");
                throw error;
              },
            );
          }
          recordRuntimeDuration(env, ctx, startedAt, "ok");
          return result;
        } catch (error) {
          recordRuntimeDuration(env, ctx, startedAt, "exception");
          throw error;
        }
      });
    },
  });
}

// Pass adapters through the constructor too; replacing this.env after super()
// would be too late for statements captured in user instance fields/constructors.
export default class extends userWorker {
  constructor(ctx, env) {
    super(ctx, wrapEnv(env, assetBindingName, dbBindingNames, objectBindingNames));
  }
}`, quote("./"+strings.TrimPrefix(entrypoint, "./")), quote("./"+strings.TrimPrefix(entrypoint, "./")), quote(assetBinding), dbBindingNamesJSON(dbBindings), objectBindingNamesJSON(objectBindings))
}

func entrypointWrapper(entrypoint, binding string, dbBindings []nanoflare.DatabaseBinding, objectBindings []nanoflare.ObjectStorageBucketBinding) string {
	return fmt.Sprintf(`import { wrapEnv as wrapRuntimeEnv } from "nanoflare-internal:runtime-bindings";
import userWorker from %s;
export * from %s;

const assetBindingName = %s;
const dbBindingNames = %s;
const objectBindingNames = %s;

function withOutputIdentity(_env, callback) { return callback(); }

function recordRuntimeDuration(env, ctx, startedAt, outcome) {
  const durationMs = Math.max(1, Date.now() - startedAt);
  const payload = [{
    scriptName: env.__NANOFLARE_APP_ID,
    eventTimestamp: Date.now(),
    durationMs,
    outcome,
  }];
  ctx?.waitUntil?.(env.__NANOFLARE_DURATION_COLLECTOR.fetch("http://nanoflare.internal/internal/runtime/durations", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(payload),
  }));
}

function scheduledController(request) {
  const url = new URL(request.url);
  const cron = url.searchParams.get("cron") || "* * * * *";
  const rawTime = Number(url.searchParams.get("time") || "");
  const scheduledTime = Number.isFinite(rawTime) && rawTime > 0 ? (rawTime < 1000000000000 ? rawTime * 1000 : rawTime) : Date.now();
  return { scheduledTime, cron, noRetry() {} };
}

async function runScheduled(request, env, ctx) {
  if (typeof userWorker.scheduled !== "function") {
    return new Response("scheduled handler not found", { status: 404 });
  }
  return withOutputIdentity(env, async () => {
    const startedAt = Date.now();
    try {
      await userWorker.scheduled(scheduledController(request), wrapRuntimeEnv(env, assetBindingName, dbBindingNames, objectBindingNames), ctx);
      recordRuntimeDuration(env, ctx, startedAt, "ok");
      return new Response(null, { status: 204 });
    } catch (error) {
      recordRuntimeDuration(env, ctx, startedAt, "exception");
      throw error;
    }
  });
}

export default {
  ...userWorker,
  async fetch(request, env, ctx) {
    if (new URL(request.url).pathname === "/cdn-cgi/handler/scheduled") {
      return runScheduled(request, env, ctx);
    }
    const assertion = request.headers.get("X-Nanoflare-User-JWT");
    if (assertion && env.__NANOFLARE_ACCESS) {
      let identity;
      Object.defineProperty(ctx, "access", { value: Object.freeze({
        getIdentity() {
          return identity ??= env.__NANOFLARE_ACCESS.fetch("https://nanoflare.internal/internal/runtime/access", {
            headers: {"X-Nanoflare-User-JWT": assertion}
          }).then(async response => {
            if (!response.ok) throw new Error("Access identity is unavailable");
            return response.json();
          });
        }
      }) });
    }
    return withOutputIdentity(env, async () => {
      const startedAt = Date.now();
      try {
        if (typeof userWorker.fetch !== "function") {
          return new Response("fetch handler not found", { status: 404 });
        }
        const response = await userWorker.fetch(request, wrapRuntimeEnv(env, assetBindingName, dbBindingNames, objectBindingNames), ctx);
        recordRuntimeDuration(env, ctx, startedAt, "ok");
        return response;
      } catch (error) {
        recordRuntimeDuration(env, ctx, startedAt, "exception");
        throw error;
      }
    });
  },
};`, quote("./"+strings.TrimPrefix(entrypoint, "./")), quote("./"+strings.TrimPrefix(entrypoint, "./")), quote(binding), dbBindingNamesJSON(dbBindings), objectBindingNamesJSON(objectBindings))
}

func serviceWorkerWrapper(script string, dbBindings []nanoflare.DatabaseBinding, objectBindings []nanoflare.ObjectStorageBucketBinding) string {
	return `import { installGlobalBindings } from "nanoflare-internal:runtime-bindings";

function __nanoflareRecordRuntimeDuration(startedAt, outcome) {
  const durationMs = Math.max(1, Date.now() - startedAt);
  const payload = [{
    scriptName: globalThis.__NANOFLARE_APP_ID,
    eventTimestamp: Date.now(),
    durationMs,
    outcome,
  }];
  globalThis.__NANOFLARE_DURATION_COLLECTOR.fetch("http://nanoflare.internal/internal/runtime/durations", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(payload),
  });
}

const __nanoflareAddEventListener = globalThis.addEventListener.bind(globalThis);
const __nanoflareScheduledListeners = [];
let __nanoflareFetchListenerCount = 0;

function __nanoflareWithOutputIdentity(callback) { return callback(); }

function __nanoflareScheduledEvent(request) {
  const url = new URL(request.url);
  const cron = url.searchParams.get("cron") || "* * * * *";
  const rawTime = Number(url.searchParams.get("time") || "");
  const scheduledTime = Number.isFinite(rawTime) && rawTime > 0 ? (rawTime < 1000000000000 ? rawTime * 1000 : rawTime) : Date.now();
  const pending = [];
  return {
    scheduledTime,
    cron,
    noRetry() {},
    waitUntil(promise) {
      pending.push(Promise.resolve(promise));
    },
    async __nanoflareRunWaitUntil() {
      await Promise.all(pending);
    },
  };
}

async function __nanoflareRunScheduledListeners(request) {
  return __nanoflareWithOutputIdentity(async () => {
    const event = __nanoflareScheduledEvent(request);
    for (const listener of __nanoflareScheduledListeners) {
      const result = listener(event);
      if (result && typeof result.then === "function") {
        event.waitUntil(result);
      }
    }
    await event.__nanoflareRunWaitUntil();
  });
}

globalThis.addEventListener = function(type, listener, options) {
  if (type === "scheduled" && typeof listener === "function") {
    __nanoflareScheduledListeners.push(listener);
    return;
  }
  if (type !== "fetch" || typeof listener !== "function") {
    return __nanoflareAddEventListener(type, listener, options);
  }
  __nanoflareFetchListenerCount++;
  return __nanoflareAddEventListener(type, (event) => {
    if (new URL(event.request.url).pathname === "/cdn-cgi/handler/scheduled") {
      event.respondWith(__nanoflareRunScheduledListeners(event.request).then(
        () => new Response(null, { status: 204 }),
        (error) => new Response(error && error.message ? error.message : "scheduled handler failed", { status: 500 }),
      ));
      return;
    }
    const startedAt = Date.now();
    const originalRespondWith = event.respondWith.bind(event);
    event.respondWith = (response) => originalRespondWith(Promise.resolve(response).then(
      (value) => {
        __nanoflareRecordRuntimeDuration(startedAt, "ok");
        return value;
      },
      (error) => {
        __nanoflareRecordRuntimeDuration(startedAt, "exception");
        throw error;
      },
    ));
    const result = __nanoflareWithOutputIdentity(() => listener(event));
    if (result && typeof result.then === "function") {
      event.waitUntil(result.catch(() => {}));
    }
    return result;
  }, options);
};

const __nanoflareObjectBindingNames = ` + objectBindingNamesJSON(objectBindings) + `;
const __nanoflareDBBindingNames = ` + dbBindingNamesJSON(dbBindings) + `;

installGlobalBindings(globalThis, __nanoflareDBBindingNames, __nanoflareObjectBindingNames);
` + "\n" + script + `

__nanoflareAddEventListener("fetch", (event) => {
  if (__nanoflareFetchListenerCount > 0 || new URL(event.request.url).pathname !== "/cdn-cgi/handler/scheduled") {
    return;
  }
  event.respondWith(__nanoflareRunScheduledListeners(event.request).then(
    () => new Response(null, { status: 204 }),
    (error) => new Response(error && error.message ? error.message : "scheduled handler failed", { status: 500 }),
  ));
});
`
}

func deploymentFormat(deployment nanoflare.Deployment) string {
	if deployment.Format != "" {
		return deployment.Format
	}
	if len(deployment.Files) == 1 {
		return "service-worker"
	}
	return "modules"
}

func deploymentServiceName(item nanoflare.ActiveDeployment) string {
	if item.Deployment.ID == "" {
		return item.App.ID
	}
	return item.App.ID + "-" + item.Deployment.ID
}

func kvServiceName(item nanoflare.ActiveDeployment, index int) string {
	return fmt.Sprintf("kv-%s-%d", deploymentServiceName(item), index)
}

func assetServiceName(item nanoflare.ActiveDeployment) string {
	return "assets-" + deploymentServiceName(item)
}

func dnsServiceName(item nanoflare.ActiveDeployment) string {
	return "dns-" + deploymentServiceName(item)
}

func dbServiceName(item nanoflare.ActiveDeployment, index int) string {
	return fmt.Sprintf("db-%s-%d", deploymentServiceName(item), index)
}

func objectServiceName(item nanoflare.ActiveDeployment, index int) string {
	return fmt.Sprintf("objects-%s-%d", deploymentServiceName(item), index)
}

func dbBindingNamesJSON(bindings []nanoflare.DatabaseBinding) string {
	names := make([]string, 0, len(bindings))
	for _, binding := range bindings {
		names = append(names, quote(binding.Binding))
	}
	return "[" + strings.Join(names, ", ") + "]"
}

func objectBindingNamesJSON(bindings []nanoflare.ObjectStorageBucketBinding) string {
	names := make([]string, 0, len(bindings))
	for _, binding := range bindings {
		names = append(names, quote(binding.Binding))
	}
	return "[" + strings.Join(names, ", ") + "]"
}

func assetBindingName(config nanoflare.AssetConfig) string {
	if strings.TrimSpace(config.Binding) == "" {
		return "ASSETS"
	}
	return strings.TrimSpace(config.Binding)
}

func entrypointFirst(files []nanoflare.WorkerFile, entrypoint string) []nanoflare.WorkerFile {
	result := make([]nanoflare.WorkerFile, 0, len(files))
	for _, file := range files {
		if file.Path == entrypoint {
			result = append(result, file)
			break
		}
	}
	for _, file := range files {
		if file.Path != entrypoint {
			result = append(result, file)
		}
	}
	return result
}

func writeAtomic(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".nanoflared-*")
	if err != nil {
		return err
	}
	tempPath := file.Name()
	defer os.Remove(tempPath)
	if _, err := file.Write(content); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(tempPath, path)
}

func workerName(value string) string {
	var out strings.Builder
	out.WriteString("worker")
	upperNext := true
	for _, char := range value {
		if char == '-' {
			upperNext = true
			continue
		}
		if upperNext && char >= 'a' && char <= 'z' {
			char -= 'a' - 'A'
		}
		upperNext = false
		out.WriteRune(char)
	}
	return out.String()
}

// capnpQuote uses UTF-8 byte escapes for all non-ASCII text. Cap'n Proto
// cannot read Go's Unicode escapes. Keep JavaScript/JSON quoting separate so
// string values and tagged template raw text remain unchanged.
func capnpQuote(source string) string {
	var out strings.Builder
	out.WriteByte('"')
	start := 0
	for i := 0; i < len(source); i++ {
		if source[i] < 128 {
			continue
		}
		quoted := strconv.Quote(source[start:i])
		out.WriteString(quoted[1 : len(quoted)-1])
		out.WriteString(`\x`)
		out.WriteByte("0123456789abcdef"[source[i]>>4])
		out.WriteByte("0123456789abcdef"[source[i]&15])
		start = i + 1
	}
	quoted := strconv.Quote(source[start:])
	out.WriteString(quoted[1 : len(quoted)-1])
	out.WriteByte('"')
	return out.String()
}

func quote(value string) string {
	return strconv.Quote(value)
}
