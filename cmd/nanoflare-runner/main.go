package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/clas/nanoflare/internal/config"
	"github.com/clas/nanoflare/internal/dnsresolver"
	"github.com/clas/nanoflare/internal/egress"
	"github.com/clas/nanoflare/internal/runner"
	"github.com/clas/nanoflare/internal/runtime"
)

func main() {
	var (
		wfpSocketDeny        = flag.String("wfp-socket-deny", envOrDefault("NANOFLARE_WFP_SOCKET_DENY", ""), "additional WFP socket destination deny list; local is denied by default")
		wfpSocketAllowLocal  = flag.Bool("wfp-socket-allow-local", envBoolOrDefault("NANOFLARE_WFP_SOCKET_ALLOW_LOCAL", false), "unsafe opt-in to WFP access to local platform services")
		wfpSocketAllow       = flag.String("wfp-socket-allow", envOrDefault("NANOFLARE_WFP_SOCKET_ALLOW", ""), "opt-in WFP socket destination allow list (including explicit public)")
		wfpSocketCAFiles     = flag.String("wfp-socket-ca-files", envOrDefault("NANOFLARE_WFP_SOCKET_CA_FILES", ""), "comma-separated PEM CA files for WFP sockets")
		addr                 = flag.String("addr", "127.0.0.1:8090", "runner control API listen address")
		configDir            = flag.String("config-dir", "./var/runner", "directory for generated runtime configuration")
		workerd              = flag.String("workerd", envOrDefault("NANOFLARE_WORKERD_EXECUTABLE", "workerd"), "path to the workerd executable")
		workerdNetworkAllow  = flag.String("workerd-network-allow", envOrDefault("NANOFLARE_WORKERD_NETWORK_ALLOW", strings.Join(config.DefaultNetworkAllow(), ",")), "comma-separated workerd outbound network allow list")
		egressProxyURL       = flag.String("workerd-egress-proxy-url", os.Getenv("NANOFLARE_WORKERD_EGRESS_PROXY_URL"), "explicit HTTP proxy URL for Worker outbound traffic")
		egressProxyResolves  = flag.Bool("workerd-egress-proxy-resolves", strings.EqualFold(os.Getenv("NANOFLARE_WORKERD_EGRESS_PROXY_RESOLVES"), "true"), "trust selected egress proxy to resolve names when local DNS fails")
		egressCAFiles        = flag.String("workerd-egress-ca-files", os.Getenv("NANOFLARE_WORKERD_EGRESS_CA_FILES"), "comma-separated corporate CA PEM files")
		egressNoProxy        = flag.String("workerd-egress-no-proxy", os.Getenv("NANOFLARE_WORKERD_EGRESS_NO_PROXY"), "comma-separated Worker destinations that bypass the egress proxy")
		dispatchLimit        = flag.String("dispatch-timeout", envOrDefault("NANOFLARE_DISPATCH_TIMEOUT", config.DefaultDispatchTimeout.String()), "dispatch wall deadline including streamed responses (Go duration in whole milliseconds)")
		egressHeaderLimit    = flag.String("workerd-egress-response-header-timeout", envOrDefault("NANOFLARE_WORKERD_EGRESS_RESPONSE_HEADER_TIMEOUT", "0"), "Worker egress response header timeout (Go duration, 0 disables)")
		egressAddr           = flag.String("workerd-egress-addr", envOrDefault("NANOFLARE_WORKERD_EGRESS_ADDR", "127.0.0.1:8082"), "private Worker egress adapter address")
		dnsConfigValue       = flag.String("dns-config", os.Getenv("NANOFLARE_DNS_CONFIG"), "inline JSON or path to the platform DNS profile configuration")
		dnsAddr              = flag.String("dns-addr", envOrDefault("NANOFLARE_DNS_ADDR", "127.0.0.1:8083"), "private Worker DNS adapter address")
		socketDir            = flag.String("runtime-socket-dir", "/tmp/nanoflare-sockets", "private directory for Worker Unix sockets")
		nanoflareRuntimeAddr = flag.String("nanoflare-runtime-addr", "127.0.0.1:8081", "nanoflared private runtime KV API address reachable from workerd")
		token                = flag.String("token", os.Getenv("NANOFLARE_RUNNER_TOKEN"), "nanoflared authentication token")
		vectorSocket         = flag.String("log-vector-socket", os.Getenv("NANOFLARE_LOG_VECTOR_SOCKET"), "optional local Vector Unix socket for structured runtime output")
	)
	flag.Parse()
	dispatchTimeout, err := config.ParseDispatchTimeout(*dispatchLimit)
	if err != nil {
		log.Fatal(err)
	}
	egressHeaderTimeout, err := time.ParseDuration(*egressHeaderLimit)
	if err != nil || egressHeaderTimeout < 0 {
		log.Fatal("workerd-egress-response-header-timeout (NANOFLARE_WORKERD_EGRESS_RESPONSE_HEADER_TIMEOUT) must be a non-negative duration")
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
		log.Fatal(err)
	}
	config.LogWFPSocketPolicy(wfpSockets)

	if *token == "" {
		log.Fatal("runner token is required")
	}
	if err := os.MkdirAll(*configDir, 0o700); err != nil {
		log.Fatal(err)
	}
	if err := os.Chmod(*configDir, 0o700); err != nil {
		log.Fatal(err)
	}

	output := runtime.NewOutputBuffer()
	forwarder := runtime.NewVectorForwarder(*vectorSocket, 1024)
	if forwarder != nil {
		output.SetForwarder(forwarder)
		defer forwarder.Close()
	}
	writer := config.NewWriter(
		filepath.Join(*configDir, "workerd.capnp"),
		filepath.Join(*configDir, "unused-traefik.yml"),
		"",
		"",
	)
	writer.SetDispatchTimeout(dispatchTimeout)
	writer.SetNanoflareRuntimeAddr(*nanoflareRuntimeAddr)
	writer.SetNetworkAllow(config.ParseNetworkAllow(*workerdNetworkAllow))
	writer.SetWFPSockets(wfpSockets)
	certificates, err := config.LoadNetworkCertificates(*egressCAFiles)
	if err != nil {
		log.Fatalf("NANOFLARE_WORKERD_EGRESS_CA_FILES: %v", err)
	}
	writer.SetNetworkCertificates(certificates)
	dnsConfig, err := dnsresolver.LoadConfig(*dnsConfigValue)
	if err != nil {
		log.Fatal(err)
	}
	dnsServer, err := dnsresolver.New(dnsConfig, *dnsAddr)
	if err != nil {
		log.Fatal(err)
	}
	if err := dnsServer.Start(); err != nil {
		log.Fatal(err)
	}
	writer.SetWorkerdDNSAddr(dnsServer.Addr())
	writer.SetDNSProfiles(dnsConfig.ProfileNames())
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = dnsServer.Close(ctx)
	}()
	if strings.TrimSpace(*egressProxyURL) != "" {
		adapter, err := egress.New(egressConfig)
		if err != nil {
			log.Fatal(err)
		}
		if err := adapter.Start(); err != nil {
			log.Fatal(err)
		}
		writer.SetWorkerdEgressAddr(adapter.Addr())
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = adapter.Close(ctx)
		}()
	}
	manager := runtime.NewDynamicManager(
		writer,
		runtime.CommandLauncher{Executable: *workerd, Output: output},
		*configDir,
		filepath.Join(*configDir, "workerd.capnp"),
		*socketDir,
		10*time.Second,
		5*time.Second,
	)
	manager.SetRuntimeControlToken(*token)
	defer manager.Close()

	server := &http.Server{Addr: *addr, Handler: runner.NewServer(manager, *token)}
	shutdown, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	go func() {
		<-shutdown.Done()
		server.Close()
	}()
	log.Printf("nanoflare-runner listening on %s", *addr)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func envOrDefault(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func envBoolOrDefault(name string, fallback bool) bool {
	value := os.Getenv(name)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		log.Fatalf("%s must be a boolean: %v", name, err)
	}
	return parsed
}
