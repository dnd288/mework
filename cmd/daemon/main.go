package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"mework/extensions"
	"mework/internal/config"
	"mework/internal/core"
	"mework/internal/egress"
	"mework/internal/engine"
	"mework/internal/eventbus"
	"mework/internal/ingress"
	"mework/internal/mezonbot"
	"mework/internal/plugins"
	"mework/internal/telemetry"
)

func main() {
	showVersion := flag.Bool("version", false, "Print core & plugin API version and exit")
	showShortVersion := flag.Bool("v", false, "Print core & plugin API version and exit")
	flag.Parse()
	if *showVersion || *showShortVersion {
		v := core.CurrentVersionInfo()
		fmt.Printf("mework v%s (plugin-api %s, commit=%s, go=%s)\n",
			v.CoreVersion, v.PluginAPIVersion, v.Commit, v.GoVersion)
		return
	}

	ver := core.CurrentVersionInfo()
	cfg := config.Load()

	log.Printf("[Main] Mework Daemon v%s (plugin-api=%s, commit=%s) starting...",
		ver.CoreVersion, ver.PluginAPIVersion, ver.Commit)
	log.Printf("[Main] Config: Port=%s, WorkerPool=%d, TTL=%v, AgentBin=%s (StreamJSON=%v), Plugins=%v, Blazo=%v (%s)",
		cfg.HTTPPort, cfg.WorkerPoolSize, cfg.IdempotencyTTL, cfg.AgentBinary, cfg.AgentStreamJSON, cfg.ListEnabledPlugins(), cfg.BlazoEnabled, cfg.BlazoEndpoint)

	store := engine.NewStore(cfg.IdempotencyTTL)
	worktreeMgr := engine.NewWorktreeManager(cfg.WorktreeBaseDir)
	notifier := egress.NewNotifier(cfg)
	approvals := mezonbot.NewApprovalStore()
	telemetryClient := telemetry.NewClient(cfg.BlazoEndpoint, cfg.BlazoEnabled)
	cfg.OnChange(func(c *config.Config) {
		endpoint, enabled := c.GetBlazoSettings()
		telemetryClient.Reconfigure(endpoint, enabled)
	})

	registry := core.NewRegistry()
	for _, m := range core.CoreManifests() {
		if err := registry.RegisterManifest(m); err != nil {
			log.Printf("[Main] Core manifest warning (%s): %v", m.ID, err)
		}
	}

	var mezonService *mezonbot.Service
	notifyFn := func(job engine.Job, result string, runErr error) {
		notifier.Notify(job, result, runErr)
		if mezonService != nil {
			mezonService.NotifyJobCompleted(job, result, runErr)
		}
	}

	dispatcher := engine.NewDispatcher(cfg.WorkerPoolSize, store, worktreeMgr, notifyFn)

	bundled, err := plugins.RegisterBundled(plugins.BundledOptions{
		Config:       cfg,
		Registry:     registry,
		Dispatcher:   dispatcher,
		Store:        store,
		Worktrees:    worktreeMgr,
		Telemetry:    telemetryClient,
		EventBus:     eventbus.Default(),
		MezonService: func() *mezonbot.Service { return mezonService },
	})
	if err != nil {
		log.Fatalf("[Main] Failed to register bundled plugins: %v", err)
	}

	mezonService = mezonbot.NewService(cfg, dispatcher, store, approvals).WithTelemetry(telemetryClient)
	plugins.AttachMezonService(cfg, mezonService, bundled)

	if err := extensions.RegisterAll(extensions.Context{
		Registry:               registry,
		Dispatcher:             dispatcher,
		Config:                 cfg,
		Approvals:              approvals,
		Telemetry:              telemetryClient,
		EventBus:               eventbus.Default(),
		RegisterApprovalAction: mezonService.RegisterApprovalAction,
	}); err != nil {
		log.Fatalf("[Main] Failed to register extensions: %v", err)
	}

	dispatcher.Start()
	mezonService.Start()
	bundled.StartIngestors()

	server := ingress.NewServer(dispatcher, store).
		WithMezonService(cfg, mezonService).
		WithRegistry(registry)
	if bundled.EmailIngestor != nil {
		server.WithEmailIngestor(bundled.EmailIngestor)
	}
	if bundled.SlackIngestor != nil {
		server.WithSlackIngestor(bundled.SlackIngestor)
	}

	requestCtx, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	httpServer := &http.Server{
		Addr:              ":" + cfg.HTTPPort,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return requestCtx },
	}

	stopChan := make(chan os.Signal, 1)
	signal.Notify(stopChan, os.Interrupt, syscall.SIGTERM)

	go func() {
		log.Printf("[Main] Ingress HTTP server & Dashboard listening on http://localhost:%s/", cfg.HTTPPort)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("[Main] HTTP server failed: %v", err)
		}
	}()

	sig := <-stopChan
	log.Printf("[Main] Received signal %v, initiating graceful shutdown...", sig)

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutdownCancel()

	// Cancel long-lived dashboard streams before waiting for HTTP handlers.
	cancelRequests()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("[Main] HTTP server shutdown error: %v", err)
	}

	log.Printf("[Main] Stopping plugins & Mezon bots...")
	bundled.Stop()
	mezonService.Stop()

	log.Printf("[Main] Stopping dispatcher and cleaning up worktrees...")
	dispatcher.Shutdown()

	log.Printf("[Main] Mework Daemon stopped cleanly.")
}
