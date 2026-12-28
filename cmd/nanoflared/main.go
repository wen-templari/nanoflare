package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/clas/nanoflare/internal/api"
	"github.com/clas/nanoflare/internal/browserstore"
	"github.com/clas/nanoflare/internal/config"
	"github.com/clas/nanoflare/internal/database"
	"github.com/clas/nanoflare/internal/dnsresolver"
	"github.com/clas/nanoflare/internal/gateway"
	"github.com/clas/nanoflare/internal/gateway/egress"
	"github.com/clas/nanoflare/internal/logs"
	"github.com/clas/nanoflare/internal/metrics"
	"github.com/clas/nanoflare/internal/nanoflare"
	"github.com/clas/nanoflare/internal/objects"
	"github.com/clas/nanoflare/internal/oidc"
	"github.com/clas/nanoflare/internal/runner"
	"github.com/clas/nanoflare/internal/runtime"
	"github.com/clas/nanoflare/internal/telemetry"
)

type runtimePublisher interface {
	Write([]nanoflare.ActiveDeployment) error
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if err := loadEnvFile(".env"); err != nil {
		return err
	}

	var (
		retentionEnabled               = flag.Bool("deployment-retention", false, "retire old inactive deployments")
		retentionKeep                  = flag.Int("deployment-retention-keep", 10, "minimum newest revisions to retain per Worker")
		retentionAge                   = flag.Duration("deployment-retention-age", 720*time.Hour, "minimum deployment age before retirement")
		orphanGrace                    = flag.Duration("deployment-orphan-grace", 0, "reconcile unreferenced deployment objects older than this duration (0 disables)")
		cleanupDryRun                  = flag.Bool("deployment-cleanup-dry-run", false, "report cleanup candidates without retiring deployments or draining deletion jobs")
		wfpSocketDeny                  = flag.String("wfp-socket-deny", envOrDefault("NANOFLARE_WFP_SOCKET_DENY", ""), "additional WFP socket destination deny list; local is denied by default")
		wfpSocketAllowLocal            = flag.Bool("wfp-socket-allow-local", envBoolOrDefault("NANOFLARE_WFP_SOCKET_ALLOW_LOCAL", false), "unsafe opt-in to WFP access to local platform services")
		wfpSocketAllow                 = flag.String("wfp-socket-allow", envOrDefault("NANOFLARE_WFP_SOCKET_ALLOW", ""), "opt-in WFP socket destination allow list (including explicit public)")
		wfpSocketCAFiles               = flag.String("wfp-socket-ca-files", envOrDefault("NANOFLARE_WFP_SOCKET_CA_FILES", ""), "comma-separated PEM CA files for WFP sockets")
		platformDispatchEnabled        = flag.Bool("enable-platform-dispatch", envBoolOrDefault("NANOFLARE_PLATFORM_DISPATCH_ENABLED", false), "administrator opt-in to trusted_shared_workerd dispatch; namespaces share a runtime without CPU interruption or hardened untrusted isolation")
		cloudflareCompatibilityEnabled = flag.Bool("enable-cloudflare-compatibility", envBoolOrDefault("NANOFLARE_CLOUDFLARE_COMPATIBILITY_ENABLED", false), "enable the experimental trusted Cloudflare management adapter; requires platform dispatch")
		assetUploadSessionLimit        = flag.String("asset-upload-session-limit", envOrDefault("NANOFLARE_ASSET_UPLOAD_SESSION_LIMIT", strconv.Itoa(nanoflare.DefaultAssetUploadSessionLimit)), "maximum active asset upload sessions per organization (positive integer)")
		assetUploadStorageLimit        = flag.String("asset-upload-storage-limit-bytes", envOrDefault("NANOFLARE_ASSET_UPLOAD_STORAGE_LIMIT_BYTES", strconv.FormatInt(nanoflare.DefaultAssetUploadStorageBytes, 10)), "asset upload staging reservation budget in bytes per organization (minimum 1048576)")
		addr                           = flag.String("addr", ":8080", "HTTP listen address")
		ingressAddr                    = flag.String("ingress-addr", envOrDefault("NANOFLARE_INGRESS_ADDR", ":8088"), "Worker HTTP listener (empty disables)")
		devTLS                         = flag.Bool("ingress-dev-tls", envBoolOrDefault("NANOFLARE_INGRESS_DEV_TLS", false), "allow an ephemeral self-signed HTTPS certificate for development")
		httpsAddr                      = flag.String("ingress-https-addr", os.Getenv("NANOFLARE_INGRESS_HTTPS_ADDR"), "Worker HTTPS listener")
		certFile                       = flag.String("ingress-tls-cert", os.Getenv("NANOFLARE_INGRESS_TLS_CERT"), "Worker TLS certificate chain file")
		keyFile                        = flag.String("ingress-tls-key", os.Getenv("NANOFLARE_INGRESS_TLS_KEY"), "Worker TLS key file")
		runtimeAddr                    = flag.String("runtime-addr", "127.0.0.1:8081", "private runtime KV API listen address")
		configDir                      = flag.String("config-dir", "./var/generated", "directory for generated runtime configuration")
		dbDir                          = flag.String("db-dir", "", "directory for nanoflare SQLite databases; defaults to <config-dir>/db")
		dbMaxSizeBytes                 = flag.Int64("db-max-size-bytes", database.DefaultDatabaseMaxBytes, "maximum size in bytes of each SQLite database")
		litestreamEnabled              = flag.Bool("litestream-enabled", false, "enable Litestream restore and replication for SQLite databases")
		litestreamBin                  = flag.String("litestream-bin", "litestream", "path to the litestream executable")
		litestreamConfig               = flag.String("litestream-config", "", "optional Litestream config file")
		deployWorkerBytes              = flag.Int64("deployment-worker-max-bytes", nanoflare.DefaultDeploymentLimits().WorkerBytes, "maximum total worker code bytes per deployment")
		deployAssetBytes               = flag.Int64("deployment-asset-max-bytes", nanoflare.DefaultDeploymentLimits().AssetBytes, "maximum bytes per static asset")
		deployRequestBytes             = flag.Int64("deployment-request-max-bytes", nanoflare.DefaultDeploymentLimits().RequestBytes, "maximum encoded deployment request bytes")
		baseHostname                   = flag.String("base-hostname", os.Getenv("NANOFLARE_BASE_HOSTNAME"), "base DNS hostname used when worker hostnames are omitted")
		workerd                        = flag.String("workerd", envOrDefault("NANOFLARE_WORKERD_EXECUTABLE", "workerd"), "path to the workerd executable")
		workerdNetworkAllow            = flag.String("workerd-network-allow", envOrDefault("NANOFLARE_WORKERD_NETWORK_ALLOW", strings.Join(config.DefaultNetworkAllow(), ",")), "comma-separated workerd outbound network allow list")
		egressProxyURL                 = flag.String("workerd-egress-proxy-url", os.Getenv("NANOFLARE_WORKERD_EGRESS_PROXY_URL"), "explicit HTTP proxy URL for Worker outbound traffic")
		egressProxyResolves            = flag.Bool("workerd-egress-proxy-resolves", strings.EqualFold(os.Getenv("NANOFLARE_WORKERD_EGRESS_PROXY_RESOLVES"), "true"), "trust selected egress proxy to resolve names when local DNS fails")
		egressCAFiles                  = flag.String("workerd-egress-ca-files", os.Getenv("NANOFLARE_WORKERD_EGRESS_CA_FILES"), "comma-separated corporate CA PEM files")
		egressNoProxy                  = flag.String("workerd-egress-no-proxy", os.Getenv("NANOFLARE_WORKERD_EGRESS_NO_PROXY"), "comma-separated Worker destinations that bypass the egress proxy")
		gatewayHeaderLimit             = flag.String("worker-gateway-response-header-timeout", envOrDefault("NANOFLARE_WORKER_GATEWAY_RESPONSE_HEADER_TIMEOUT", "0"), "Worker gateway response header timeout (Go duration, 0 disables)")
		dispatchLimit                  = flag.String("dispatch-timeout", envOrDefault("NANOFLARE_DISPATCH_TIMEOUT", config.DefaultDispatchTimeout.String()), "dispatch wall deadline including streamed responses (Go duration in whole milliseconds)")
		egressHeaderLimit              = flag.String("workerd-egress-response-header-timeout", envOrDefault("NANOFLARE_WORKERD_EGRESS_RESPONSE_HEADER_TIMEOUT", "0"), "Worker egress response header timeout (Go duration, 0 disables)")
		egressAddr                     = flag.String("workerd-egress-addr", envOrDefault("NANOFLARE_WORKERD_EGRESS_ADDR", "127.0.0.1:8082"), "private Worker egress adapter address")
		dnsConfigValue                 = flag.String("dns-config", os.Getenv("NANOFLARE_DNS_CONFIG"), "inline JSON or path to the platform DNS profile configuration")
		dnsAddr                        = flag.String("dns-addr", envOrDefault("NANOFLARE_DNS_ADDR", "127.0.0.1:8083"), "private Worker DNS adapter address")
		wfpDNS                         = flag.Bool("wfp-dns", envBoolOrDefault("NANOFLARE_WFP_DNS", true), "allow trusted WFP scripts to query the platform default resolver; disabling rejects JSON DoH without public fallback")
		socketDir                      = flag.String("runtime-socket-dir", "/tmp/nanoflare-sockets", "private directory for Worker Unix sockets")
		prometheus                     = flag.String("prometheus-url", "http://127.0.0.1:9090", "Prometheus base URL for worker traffic metrics")
		lokiURL                        = flag.String("loki-url", os.Getenv("NANOFLARE_LOKI_URL"), "Loki base URL for persistent worker output")
		metricsToken                   = flag.String("metrics-token", os.Getenv("NANOFLARE_METRICS_TOKEN"), "operator bearer credential for the global Prometheus exporter; empty disables it")
		workerLogsEnabled              = flag.Bool("worker-logs-enabled", true, "Collect attributed Worker logs")
		workerLogSample                = flag.Int("worker-log-sample-percent", 100, "Attributed Worker log sample percentage (0-100)")
		workerLogPatterns              = flag.String("worker-log-redact-patterns", "[]", "JSON array of extra log redaction regular expressions; known secret values are always redacted")
		vectorSocket                   = flag.String("log-vector-socket", os.Getenv("NANOFLARE_LOG_VECTOR_SOCKET"), "optional local Vector Unix socket for structured runtime output")
		runnerURL                      = flag.String("runner-url", "", "nanoflare-runner control API URL; empty starts workerd directly")
		runnerToken                    = flag.String("runner-token", os.Getenv("NANOFLARE_RUNNER_TOKEN"), "nanoflare-runner authentication token")
		authSecret                     = flag.String("control-auth-secret", envOrDefault("NANOFLARE_AUTH_SECRET", "nanoflare-development-control-secret"), "JWT signing secret for control-plane email/password auth")
		oidcSessionIdle                = flag.Duration("oidc-session-idle", envDurationOrDefault("NANOFLARE_OIDC_SESSION_IDLE", oidc.DefaultBrowserIdleTTL), "Worker browser session idle limit")
		oidcSessionAbsolute            = flag.Duration("oidc-session-absolute", envDurationOrDefault("NANOFLARE_OIDC_SESSION_ABSOLUTE", oidc.DefaultBrowserAbsoluteTTL), "Worker browser session absolute limit")
		oidcScopes                     = flag.String("oidc-scopes", envOrDefault("NANOFLARE_OIDC_SCOPES", oidc.DefaultBrowserScopes), "Worker OIDC scopes; configure IdP refresh-token issuance")
		oidcIssuer                     = flag.String("oidc-issuer", os.Getenv("NANOFLARE_OIDC_ISSUER"), "OIDC issuer URL for protected worker routes")
		oidcAudience                   = flag.String("oidc-audience", os.Getenv("NANOFLARE_OIDC_AUDIENCE"), "OIDC audience expected in protected worker JWTs")
		oidcEmail                      = flag.String("oidc-email-claim", envOrDefault("NANOFLARE_OIDC_EMAIL_CLAIM", "email"), "OIDC email claim fallback used when userinfo omits email")
		oidcClientID                   = flag.String("oidc-client-id", os.Getenv("NANOFLARE_OIDC_CLIENT_ID"), "OIDC client ID for browser login flow; defaults to oidc-audience when omitted")
		oidcSecret                     = flag.String("oidc-client-secret", os.Getenv("NANOFLARE_OIDC_CLIENT_SECRET"), "OIDC client secret for browser login flow")
		oidcPublic                     = flag.String("oidc-public-url", os.Getenv("NANOFLARE_OIDC_PUBLIC_URL"), "Public control-plane base URL for browser login callback routing, for example https://nanoflare.example.com:8443")
		oidcCookie                     = flag.String("oidc-cookie-domain", os.Getenv("NANOFLARE_OIDC_COOKIE_DOMAIN"), "Optional parent cookie domain shared by the callback host and worker hosts, for example .local.nbtca.space")
		controlOIDCIssuer              = flag.String("control-oidc-issuer", os.Getenv("NANOFLARE_CONTROL_OIDC_ISSUER"), "OIDC issuer URL for console login")
		controlOIDCEmail               = flag.String("control-oidc-email-claim", envOrDefault("NANOFLARE_CONTROL_OIDC_EMAIL_CLAIM", "email"), "OIDC email claim used when userinfo omits email during console login")
		controlOIDCClientID            = flag.String("control-oidc-client-id", os.Getenv("NANOFLARE_CONTROL_OIDC_CLIENT_ID"), "OIDC client ID for console login")
		controlOIDCSecret              = flag.String("control-oidc-client-secret", os.Getenv("NANOFLARE_CONTROL_OIDC_CLIENT_SECRET"), "OIDC client secret for console login")
		controlOIDCPublic              = flag.String("control-oidc-public-url", os.Getenv("NANOFLARE_CONTROL_OIDC_PUBLIC_URL"), "Public console base URL for OIDC login callbacks, for example https://console.example.com")
		controlOIDCDirect              = flag.Bool("control-oidc-direct-login", envBoolOrDefault("NANOFLARE_CONTROL_OIDC_DIRECT_LOGIN", false), "start console OIDC login directly instead of showing the login form first")
		otelEndpoint                   = flag.String("otel-endpoint", os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"), "optional OTLP/gRPC endpoint URL for distributed traces")
		otelSampleRatio                = flag.Float64("otel-sample-ratio", envFloatOrDefault("NANOFLARE_OTEL_SAMPLE_RATIO", 0.1), "fraction of root traces to sample, from 0 to 1")
	)
	flag.Parse()
	if *retentionKeep < 1 || *retentionAge <= 0 || *orphanGrace < 0 {
		return errors.New("deployment retention count and age must be positive and orphan grace must be non-negative")
	}
	cleanup := nanoflare.DeploymentCleanupOptions{OrphanGrace: *orphanGrace, DryRun: *cleanupDryRun}
	if *retentionEnabled {
		cleanup.Retention = &nanoflare.DeploymentRetention{Keep: *retentionKeep, MaxAge: *retentionAge}
	}
	if (*retentionEnabled || *orphanGrace > 0) && os.Getenv("DATABASE_URL") == "" {
		return errors.New("deployment cleanup needs persistent Worker metadata (DATABASE_URL)")
	}
	gatewayHeaderTimeout, err := time.ParseDuration(*gatewayHeaderLimit)
	if err != nil || gatewayHeaderTimeout < 0 {
		return errors.New("worker-gateway-response-header-timeout (NANOFLARE_WORKER_GATEWAY_RESPONSE_HEADER_TIMEOUT) must be a non-negative duration")
	}
	dispatchTimeout, err := config.ParseDispatchTimeout(*dispatchLimit)
	if err != nil {
		return err
	}
	egressHeaderTimeout, err := time.ParseDuration(*egressHeaderLimit)
	if err != nil || egressHeaderTimeout < 0 {
		return errors.New("workerd-egress-response-header-timeout (NANOFLARE_WORKERD_EGRESS_RESPONSE_HEADER_TIMEOUT) must be a non-negative duration")
	}
	sessionLimit, err := strconv.Atoi(*assetUploadSessionLimit)
	if err != nil || sessionLimit < 1 {
		return errors.New("asset-upload-session-limit (NANOFLARE_ASSET_UPLOAD_SESSION_LIMIT) must be a positive integer")
	}
	storageLimit, err := strconv.ParseInt(*assetUploadStorageLimit, 10, 64)
	if err != nil || storageLimit < nanoflare.MinAssetUploadReservationBytes {
		return fmt.Errorf("asset-upload-storage-limit-bytes (NANOFLARE_ASSET_UPLOAD_STORAGE_LIMIT_BYTES) must be an integer of at least %d bytes", nanoflare.MinAssetUploadReservationBytes)
	}
	egressConfig := egress.Config{
		ResponseHeaderTimeout: egressHeaderTimeout,
		ProxyResolves:         *egressProxyResolves,
		NetworkAllow:          config.ParseNetworkAllow(*workerdNetworkAllow),
		ProxyURL:              *egressProxyURL,
		CAFiles:               egress.ParseCAFiles(*egressCAFiles),
		NoProxy:               egress.ParseNoProxy(*egressNoProxy),
		Addr:                  *egressAddr,
	}
	wfpSockets, err := config.LoadWFPSocketPolicy(*wfpSocketAllow, *wfpSocketDeny, *wfpSocketCAFiles, *wfpSocketAllowLocal)
	if err != nil {
		return err
	}
	config.LogWFPSocketPolicy(wfpSockets)
	if *cloudflareCompatibilityEnabled && !*platformDispatchEnabled {
		return errors.New("Cloudflare compatibility requires --enable-platform-dispatch (or NANOFLARE_PLATFORM_DISPATCH_ENABLED=true)")
	}

	if *platformDispatchEnabled {
		log.Print("Workers for Platforms enabled: trusted_shared_workerd; namespaces share a runtime failure boundary, with no CPU interruption or hardened untrusted isolation")
	}

	if err := os.MkdirAll(*configDir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(*configDir, 0o700); err != nil {
		return err
	}
	if *dbDir == "" {
		*dbDir = filepath.Join(*configDir, "db")
	}

	// Keep signal handling installed until all deferred cleanup, including
	// PostgreSQL unregistration, has completed.
	// Only listener failures set a cause on serveCtx. Signals cancel its child.
	serveCtx, fail := context.WithCancelCause(context.Background())
	defer fail(nil)
	shutdown, stopSignals := signal.NotifyContext(serveCtx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	shutdownTracing, err := telemetry.ConfigureTracing(ctx, telemetry.TracingConfig{
		Endpoint:    *otelEndpoint,
		ServiceName: envOrDefault("OTEL_SERVICE_NAME", "nanoflared"),
		SampleRatio: *otelSampleRatio,
	})
	if err != nil {
		return err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownTracing(ctx); err != nil {
			log.Printf("shut down OpenTelemetry tracing: %v", err)
		}
	}()
	if strings.TrimSpace(*otelEndpoint) != "" {
		log.Printf("exporting OpenTelemetry traces to %s", *otelEndpoint)
	}

	var store nanoflare.Repository = nanoflare.NewStore()
	var persistentBrowserSessions browserstore.Store
	var objectStore nanoflare.ObjectStore
	storageConfig, storageEnabled, err := s3ConfigFromEnv()
	if err != nil {
		return err
	}
	if storageEnabled {
		objectStore, err = objects.Open(ctx, storageConfig)
		if err != nil {
			return err
		}
		log.Print("using S3 object store")
	}
	if databaseURL := os.Getenv("DATABASE_URL"); databaseURL != "" {
		postgres, err := database.Open(ctx, databaseURL)
		if err != nil {
			return err
		}
		defer func() {
			if err := postgres.Close(); err != nil {
				log.Printf("close PostgreSQL repository: %v", err)
			}
		}()
		store = postgres
		persistentBrowserSessions = postgres
		log.Print("using PostgreSQL repository")
	}

	if !storageEnabled && (*retentionEnabled || *orphanGrace > 0) {
		return errors.New("deployment cleanup requires object storage")
	}
	output := runtime.NewOutputBuffer()
	forwarder := runtime.NewVectorForwarder(*vectorSocket, 1024)
	if forwarder != nil {
		output.SetForwarder(forwarder)
		defer forwarder.Close()
	}
	durationTelemetry, err := runtime.NewPersistentDurationTelemetry(filepath.Join(*configDir, "duration-telemetry.json"))
	if err != nil {
		return err
	}
	var publisher runtimePublisher
	var runtimeEnsurer api.RuntimeEnsurer
	var remoteRunner *runner.Client
	var closeRuntime func()
	routes := &gateway.Routes{}
	var callbackHost string
	if *oidcPublic != "" {
		parsed, err := url.Parse(*oidcPublic)
		if err != nil || parsed.Hostname() == "" {
			return errors.New("invalid OIDC public URL")
		}
		callbackHost = parsed.Hostname()
	}
	if *runnerURL != "" && *runnerToken == "" {
		return errors.New("runner token is required in remote runner mode")
	}
	if *runnerToken == "" {
		*runnerToken = rand.Text()
	}
	egressConfig.Token = config.EgressToken(*runnerToken)
	adapter, err := egress.New(egressConfig)
	if err != nil {
		return err
	}
	if err := adapter.Start(); err != nil {
		return err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = adapter.Close(ctx)
	}()
	dnsServer, dnsConfig, err := platformDNS(*dnsConfigValue, *dnsAddr, *runnerURL != "", *platformDispatchEnabled && *wfpDNS)
	if err != nil {
		return err
	}
	if *runnerURL != "" {
		client := runner.NewClient(*runnerURL, *runnerToken, routes)
		remoteRunner = client
		publisher = client
		runtimeEnsurer = client
	} else {
		writer := config.NewRuntimeWriter(filepath.Join(*configDir, "workerd.capnp"), routes)
		writer.SetDispatchTimeout(dispatchTimeout)
		writer.SetNanoflareRuntimeAddr(*runtimeAddr)
		writer.SetNetworkAllow(config.ParseNetworkAllow(*workerdNetworkAllow))
		writer.SetWFPSockets(wfpSockets)
		certificates, err := config.LoadNetworkCertificates(*egressCAFiles)
		if err != nil {
			return fmt.Errorf("NANOFLARE_WORKERD_EGRESS_CA_FILES: %w", err)
		}
		writer.SetNetworkCertificates(certificates)
		if err := dnsServer.Start(); err != nil {
			return err
		}
		writer.SetWorkerdDNSAddr(dnsServer.Addr())
		writer.SetDNSProfiles(dnsConfig.ProfileNames())
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = dnsServer.Close(ctx)
		}()
		writer.SetWorkerdEgressAddr(adapter.Addr())
		writer.SetEgressToken(egressConfig.Token)
		manager := runtime.NewDynamicManager(
			writer,
			runtime.CommandLauncher{Executable: *workerd, Output: output},
			*configDir,
			filepath.Join(*configDir, "workerd.capnp"),
			*socketDir,
			10*time.Second,
			5*time.Second,
		)
		manager.SetRuntimeControlToken(*runnerToken)
		publisher = manager
		runtimeEnsurer = manager
		closeRuntime = func() {
			if err := manager.Close(); err != nil {
				log.Printf("close runtime manager: %v", err)
			}
		}
	}

	var outputReader nanoflare.WorkerOutputReader = output
	if strings.TrimSpace(*lokiURL) != "" {
		outputReader = logs.NewLokiReader(*lokiURL)
		log.Printf("using Loki worker output at %s", *lokiURL)
	}
	service := nanoflare.NewServiceWithConsole(store, publisher, objectStore, outputReader, metrics.NewCombinedReader(metrics.NewClient(*prometheus), durationTelemetry))
	if err := service.SetAssetUploadSessionLimit(sessionLimit); err != nil {
		return err
	}
	if err := service.SetAssetUploadStorageLimit(storageLimit); err != nil {
		return err
	}
	if err := service.SetDeploymentLimits(nanoflare.DeploymentLimits{WorkerBytes: *deployWorkerBytes, AssetBytes: *deployAssetBytes, RequestBytes: *deployRequestBytes}); err != nil {
		return err
	}
	compatibilityDate, err := runtime.CompatibilityDate(*workerd)
	if err != nil {
		return err
	}
	if err := service.SetMaxCompatibilityDate(compatibilityDate); err != nil {
		return err
	}
	log.Printf("workerd compatibility date: %s", compatibilityDate)
	litestream := database.NewLitestreamSupervisor(*litestreamEnabled, *litestreamBin, *litestreamConfig)
	if litestream.Enabled() && strings.TrimSpace(*litestreamConfig) == "" {
		replica, err := generatedLitestreamReplicaConfig()
		if err != nil {
			return err
		}
		if err := litestream.UseGeneratedConfig(filepath.Join(*configDir, "litestream.generated.yml"), replica); err != nil {
			return err
		}
	}
	dbRuntime, err := database.NewSQLiteManagerWithSizeLimit(*dbDir, litestream, *dbMaxSizeBytes)
	if err != nil {
		return err
	}
	service.SetDBExecutor(dbRuntime)
	if litestream.Enabled() {
		if err := litestream.Start(context.Background()); err != nil {
			return err
		}
		log.Print("using Litestream for SQLite backup replication")
	}
	service.SetDispatchTimeout(dispatchTimeout)
	service.SetPlatformDispatchEnabled(*platformDispatchEnabled)
	var redactions []string
	if err := json.Unmarshal([]byte(*workerLogPatterns), &redactions); err != nil {
		return err
	}
	if err := service.SetTelemetryPolicy(nanoflare.TelemetryPolicy{Enabled: *workerLogsEnabled, SamplePercent: *workerLogSample, RedactPatterns: redactions}); err != nil {
		return err
	}
	if *baseHostname != "" {
		if err := service.SetBaseHostname(*baseHostname); err != nil {
			return err
		}
	}
	if value := os.Getenv("NANOFLARE_SECRET_KEY"); value != "" {
		codec, err := nanoflare.NewSecretCodec(value)
		if err != nil {
			return err
		}
		service.SetSecretCodec(codec)
	}
	if checker, ok := publisher.(interface {
		RuntimeDeploymentLive(context.Context, string, string) (bool, error)
	}); ok {
		service.SetRuntimeDeploymentChecker(checker.RuntimeDeploymentLive)
	}
	if checker, ok := publisher.(interface {
		RuntimeInstanceLive(context.Context, string, string, string) (bool, error)
	}); ok {
		service.SetRuntimeInstanceChecker(checker.RuntimeInstanceLive)
	}

	var browserSessions browserstore.Store
	var authenticator api.Authenticator
	if *oidcIssuer != "" && *oidcAudience != "" {
		clientID := *oidcClientID
		if clientID == "" {
			clientID = *oidcAudience
		}
		verifier := oidc.NewBrowserVerifier(*oidcIssuer, *oidcAudience, *oidcEmail, clientID, *oidcSecret, *oidcPublic, *oidcCookie, nil)
		if verifier.BrowserFlowEnabled() {
			sessions, warning := selectBrowserSessionStore(persistentBrowserSessions, os.Getenv("NANOFLARE_SECRET_KEY"))
			if warning != "" {
				log.Print(warning)
			}

			browserSessions = sessions
			if err := verifier.ConfigureBrowserSessions(sessions, os.Getenv("NANOFLARE_SECRET_KEY"), *oidcSessionIdle, *oidcSessionAbsolute, *oidcScopes); err != nil {
				return err
			}
		}
		if err := verifier.ValidateBrowserConfig(); err != nil {
			return err
		}
		if verifier.BrowserFlowEnabled() {
			log.Printf("nanoflared oidc callback URL %s", verifier.RedirectURL())
		}
		authenticator = verifier
	}
	controlAuth := nanoflare.NewControlAuthService(store, *authSecret)
	oauth := nanoflare.NewOAuthService(store)
	server := api.NewServerWithRuntimeAndOAuth(service, authenticator, controlAuth, oauth, runtimeEnsurer)
	server.Ingress.SetWorkerGatewayResponseHeaderTimeout(gatewayHeaderTimeout)
	server.SetDurationTelemetry(durationTelemetry)
	server.SetMetricsToken(*metricsToken)
	server.SetCloudflareCompatibilityEnabled(*cloudflareCompatibilityEnabled)
	server.SetLogForwarderStats(forwarder)
	if remoteRunner != nil {
		server.SetRunnerResourceReader(remoteRunner.Resources)
	}
	server.SetPartnerService(nanoflare.NewPartnerService(store))
	if *controlOIDCIssuer != "" && *controlOIDCClientID != "" && *controlOIDCPublic != "" {
		controlVerifier := oidc.NewConsoleVerifier(*controlOIDCIssuer, *controlOIDCEmail, *controlOIDCClientID, *controlOIDCSecret, *controlOIDCPublic, nil)
		if err := controlVerifier.ValidateBrowserConfig(); err != nil {
			return err
		}
		log.Printf("nanoflared control oidc callback URL %s", controlVerifier.RedirectURL())
		server.SetControlOIDC(controlVerifier)
		server.SetControlOIDCDirectLogin(*controlOIDCDirect)
	}
	dispatchTransport, err := egress.NewHTTPTransport(egressConfig)
	if err != nil {
		return err
	}
	// The platform resolver also exists with a remote runner. Dispatch DNS uses
	// nanoflared's default profile, while ordinary Workers use their runner's.
	runtimeMux := newRuntimeMuxWithControl(service, server, durationTelemetry, platformDNSOutbound(dispatchTransport, dnsServer, *wfpDNS), *runnerToken, output)
	defer runtimeMux.Close()

	if shutdown.Err() != nil {
		return nil
	}
	runtimeServer := &http.Server{Addr: *runtimeAddr, Handler: runtimeMux}
	privateListener, err := net.Listen("tcp", *runtimeAddr)
	if err != nil {
		return err
	}
	// Keep runtime callbacks available while the embedded manager closes its session.
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = runtimeServer.Shutdown(ctx)
	}()
	if closeRuntime != nil {
		defer closeRuntime()
	}
	if postgres, ok := store.(*database.Postgres); ok {
		// Let the INSERT finish even on SIGTERM so Close knows which row to remove.
		registrationCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		err := postgres.RegisterCleanupParticipant(registrationCtx)
		stop()
		if err != nil {
			_ = privateListener.Close()
			return err
		}
	}
	go func() {
		log.Printf("nanoflared runtime API listening on %s", *runtimeAddr)
		if err := runtimeServer.Serve(privateListener); err != nil && err != http.ErrServerClosed {
			fail(fmt.Errorf("runtime API: %w", err))
		}
	}()

	if shutdown.Err() != nil {
		return context.Cause(serveCtx)
	}
	if err := service.ReconcileRuntime(); err != nil {
		return err
	}

	if shutdown.Err() != nil {
		return context.Cause(serveCtx)
	}
	listeners, err := gateway.Listen(server.Ingress.Public(routes, callbackHost), *ingressAddr, *httpsAddr, *certFile, *keyFile, *devTLS, fail)
	if err != nil {
		return err
	}
	log.Printf("nanoflared listening on %s", *addr)
	log.Printf("runtime configs will be written to %s", *configDir)
	httpServer := &http.Server{Addr: *addr, Handler: server}

	if sessions := browserSessions; sessions != nil {
		go func() {
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-shutdown.Done():
					return
				case <-ticker.C:
					cleanupCtx, cancel := context.WithTimeout(shutdown, 10*time.Second)
					if err := sessions.CleanupBrowserRecords(cleanupCtx); err != nil {
						log.Printf("OIDC browser record cleanup failed: %v", err)
					}
					cancel()
				}
			}
		}()
	}
	if storageEnabled {
		stopCleanup := service.StartDeploymentCleanup(shutdown, cleanup)
		defer stopCleanup()
	}
	stopAssetCleanup := service.StartAssetUploadCleanup(shutdown, time.Minute, func(err error) { log.Printf("asset staging cleanup: %v", err) })
	defer stopAssetCleanup()
	stopObjectUsage := service.StartObjectUsageReconciliation(shutdown, func(err error) { log.Printf("object usage reconciliation: %v", err) })
	defer stopObjectUsage()
	stopObjectCleanup := service.StartObjectTransferCleanup(shutdown, func(err error) { log.Printf("object staging cleanup: %v", err) })
	defer stopObjectCleanup()
	stopBucketJobs := service.StartBucketJobs(shutdown, func(err error) { log.Printf("bucket jobs: %v", err) })
	defer stopBucketJobs()
	if remoteRunner != nil {
		stopReconciliation := remoteRunner.StartReconciliation(shutdown, 5*time.Second, service.ReconcileRuntime, func(err error) {
			log.Printf("remote runner reconciliation: %v", err)
		})
		defer stopReconciliation()
	}
	go func() {
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			fail(fmt.Errorf("control API: %w", err))
		}
	}()
	<-shutdown.Done()
	drain, stopDrain := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopDrain()
	listeners.Shutdown(drain)
	_ = httpServer.Shutdown(drain)
	return context.Cause(serveCtx)
}

func envOrDefault(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func envBoolOrDefault(name string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		log.Fatal(err)
	}
	return parsed
}

func envFloatOrDefault(name string, fallback float64) float64 {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		log.Fatal(err)
	}
	return parsed
}

func newRuntimeMux(service *nanoflare.Service, server *api.Server, durationTelemetry *runtime.DurationTelemetry, outputs ...api.RuntimeLogAppender) *privateRuntimeMux {
	return newRuntimeMuxWithControl(service, server, durationTelemetry, nil, "", outputs...)
}
func newRuntimeMuxWithOutbound(service *nanoflare.Service, server *api.Server, durationTelemetry *runtime.DurationTelemetry, outbound http.RoundTripper, outputs ...api.RuntimeLogAppender) *privateRuntimeMux {
	return newRuntimeMuxWithControl(service, server, durationTelemetry, outbound, "", outputs...)
}
func newRuntimeMuxWithControl(service *nanoflare.Service, server *api.Server, durationTelemetry *runtime.DurationTelemetry, outbound http.RoundTripper, token string, outputs ...api.RuntimeLogAppender) *privateRuntimeMux {
	runtimeMux := http.NewServeMux()
	executions := api.NewRuntimeExecutionServer(service, token, outputs...)
	runtimeMux.Handle("/internal/runtime/executions/", executions)
	if durationTelemetry != nil {
		service.SetDispatchObservationSink(func(event nanoflare.DispatchObservation) {
			durationTelemetry.RecordBatch([]runtime.DurationTraceEvent{{ScriptName: event.WorkerID, EventTimestamp: float64(event.At.UnixMilli()), DurationMs: event.ElapsedMS, Outcome: event.Outcome}})
		})
	}

	runtimeKV := api.NewRuntimeKVServer(service)
	runtimeDB := api.NewRuntimeDBServer(service)
	runtimeAssets := api.NewRuntimeAssetServer(service)
	runtimeDurations := api.NewRuntimeDurationServer(service, durationTelemetry)
	var output api.RuntimeLogAppender
	if len(outputs) > 0 {
		output = outputs[0]
	}
	runtimeMux.Handle("/internal/runtime/dispatch/", api.NewRuntimeDispatchServer(service, server, outbound).SetLogOutput(output))
	runtimeMux.Handle("/internal/runtime/access", server.RuntimeAccessHandler())
	runtimeMux.Handle("/internal/runtime/logs", api.NewRuntimeLogServer(service, output))
	runtimeMux.Handle("/internal/runtime/objects/", server)
	runtimeMux.Handle("/internal/runtime/durations", runtimeDurations)
	resourceHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Nanoflare-Object-Bucket-ID") != "" {
			server.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("X-Nanoflare-Binding") == "assets" {
			runtimeAssets.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("X-Nanoflare-Binding") == "db" {
			runtimeDB.ServeHTTP(w, r)
			return
		}
		runtimeKV.ServeHTTP(w, r)
	})
	runtimeMux.Handle("/", resourceHandler)
	runtimeMux.Handle("/internal/runtime/resources/", http.StripPrefix("/internal/runtime/resources", resourceHandler))
	runtimeMux.Handle("/internal/runtime/assets/", runtimeAssets)
	return &privateRuntimeMux{ServeMux: runtimeMux, executions: executions}
}

// privateRuntimeMux owns control sessions for the lifetime of the private server.
type privateRuntimeMux struct {
	*http.ServeMux
	executions *api.RuntimeExecutionServer
}

func (m *privateRuntimeMux) Close() error { return m.executions.Close() }

// Split deployments need an in-process resolver only when WFP is enabled.
// The local adapter listen address is irrelevant to that mode.
func platformDNS(value, addr string, remote, dispatch bool) (*dnsresolver.Server, dnsresolver.Config, error) {
	if remote && !dispatch {
		return nil, dnsresolver.Config{}, nil
	}
	config, err := dnsresolver.LoadConfig(value)
	if err != nil {
		return nil, config, err
	}
	if remote {
		addr = "127.0.0.1:0"
	}
	server, err := dnsresolver.New(config, addr)
	return server, config, err
}

// A missing resolver still intercepts DoH and fails closed.
func platformDNSOutbound(next http.RoundTripper, server *dnsresolver.Server, enabled bool) http.RoundTripper {
	if !enabled || server == nil {
		return dnsresolver.DoHTransport(next, nil)
	}
	return dnsresolver.DoHTransport(next, server)
}

func envDurationOrDefault(name string, fallback time.Duration) time.Duration {
	if value := os.Getenv(name); value != "" {
		duration, err := time.ParseDuration(value)
		if err != nil {
			log.Fatalf("invalid duration for %s", name)
		}
		return duration
	}
	return fallback
}

// Select the explicitly opened browser store, independently of repository wrappers.
// Preserve existing keyless deployments without ever persisting plaintext tokens.
func selectBrowserSessionStore(persistent browserstore.Store, key string) (browserstore.Store, string) {
	if persistent == nil {
		return browserstore.NewMemory(), "OIDC browser sessions use memory and will not survive restart; configure DATABASE_URL and NANOFLARE_SECRET_KEY for persistence"
	}
	if strings.TrimSpace(key) == "" {
		return browserstore.NewMemory(), "WARNING: DATABASE_URL is configured but NANOFLARE_SECRET_KEY is empty; OIDC browser sessions remain process-local for upgrade compatibility and will not survive restart; set a stable NANOFLARE_SECRET_KEY to enable encrypted persistence"
	}
	return persistent, ""
}
