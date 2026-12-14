// Command alex is the single-binary entry point running hub, node, pair, doctor, inspect, backup, upgrade, and version.
package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/driver"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/reactor"
	"github.com/open-alex/alex/internal/server"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

const (
	defaultHubListenAddr = "127.0.0.1:9740"
	defaultHubURL        = "http://127.0.0.1:9740"
)

func main() {
	root := newRootCmd()
	root.SilenceErrors = true // Print CLI errors once with the program name.
	if err := root.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "alex: %v\n", err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	var homeOverride string
	root := &cobra.Command{
		Use:          "alex",
		Short:        "Alex personal context hub and multi-harness orchestrator",
		SilenceUsage: true,
	}
	root.PersistentFlags().StringVar(&homeOverride, "home", "", "Override $ALEX_HOME (default ~/.alex)")

	root.AddCommand(
		newHubCmd(&homeOverride),
		newNodeCmd(&homeOverride),
		newPairCmd(&homeOverride),
		newTokenCmd(&homeOverride),
		newSetupCmd(&homeOverride),
		newBridgeCmd(&homeOverride),
		newDoctorCmd(&homeOverride),
		newInspectCmd(&homeOverride),
		newBackupCmd(&homeOverride),
		newUpgradeCmd(&homeOverride),
		newVersionCmd(),
	)
	return root
}

func newHubCmd(homeOverride *string) *cobra.Command {
	var (
		hubID          string
		listenAddr     string
		publicWebURL   string
		secureCookie   bool
		metricsToken   string
		trustedProxies []string
		bootstrapToken bool
		maxRunCost     float64
		maxMatterCost  float64
		maxDailyCost   float64
		allowStdioMCP  bool
	)
	cmd := &cobra.Command{
		Use:   "hub",
		Short: "Run the Alex Hub control plane",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			ctx = obs.WithLogger(ctx, obs.NewLogger(os.Stderr, slog.LevelInfo))

			home, err := fsroot.ResolveHome(*homeOverride)
			if err != nil {
				return err
			}
			hubRoot, err := home.OpenHub(hubID, true)
			if err != nil {
				return err
			}
			defer func() {
				if closeErr := hubRoot.Close(); closeErr != nil {
					obs.Logger(ctx).Warn("close hub root failed", "err", closeErr)
				}
			}()

			var loadedTriageCfg *domain.TriageConfig
			var loadedMediaCfg *domain.MediaConfig
			if fileCfg, loaded, cfgErr := loadHubFileConfig(hubRoot); cfgErr != nil {
				return cfgErr
			} else if loaded {
				if fileCfg.Triage != nil {
					cp := *fileCfg.Triage
					loadedTriageCfg = &cp
				}
				if fileCfg.Media != nil {
					cp := *fileCfg.Media
					loadedMediaCfg = &cp
				}
				if !cmd.Flags().Changed("listen") && fileCfg.Listen != "" {
					listenAddr = fileCfg.Listen
				}
				if !cmd.Flags().Changed("public-web-url") && fileCfg.PublicWebURL != "" {
					publicWebURL = fileCfg.PublicWebURL
				}
				if !cmd.Flags().Changed("secure-cookie") && fileCfg.SecureCookie != nil {
					secureCookie = *fileCfg.SecureCookie
				}
				if !cmd.Flags().Changed("metrics-token") && fileCfg.MetricsToken != "" {
					metricsToken = fileCfg.MetricsToken
				}
				if !cmd.Flags().Changed("trusted-proxy") && len(fileCfg.TrustedProxies) > 0 {
					trustedProxies = fileCfg.TrustedProxies
				}
				if !cmd.Flags().Changed("allow-stdio-mcp") && fileCfg.AllowStdioMCP != nil {
					allowStdioMCP = *fileCfg.AllowStdioMCP
				}
				if !cmd.Flags().Changed("max-run-cost") && fileCfg.MaxRunCostUSD != nil {
					maxRunCost = *fileCfg.MaxRunCostUSD
				}
				if !cmd.Flags().Changed("max-matter-cost") && fileCfg.MaxMatterCostUSD != nil {
					maxMatterCost = *fileCfg.MaxMatterCostUSD
				}
				if !cmd.Flags().Changed("max-daily-cost") && fileCfg.MaxDailyCostUSD != nil {
					maxDailyCost = *fileCfg.MaxDailyCostUSD
				}
			}

			metrics := obs.NewMetrics()
			tracer := obs.NewLocalTracer(1024)
			defer func() {
				if shutErr := tracer.Provider.Shutdown(context.Background()); shutErr != nil {
					obs.Logger(ctx).Warn("shutdown tracer failed", "err", shutErr)
				}
			}()

			st, err := sqlite.Open(ctx, hubRoot.DBPath(), metrics)
			if err != nil {
				return err
			}
			defer func() {
				if closeErr := st.Close(); closeErr != nil {
					obs.Logger(ctx).Warn("close store failed", "err", closeErr)
				}
			}()

			auth := vault.NewAuthService(st.Auth())
			if bootstrapToken {
				tok, err := auth.IssueAccessToken(ctx, domain.DefaultAuthScope(), "bootstrap-owner", []string{"*"}, 0)
				if err != nil {
					return err
				}
				if _, err := fmt.Fprintf(os.Stdout, "ALEX_BOOTSTRAP_TOKEN=%s\n", tok); err != nil {
					return err
				}
			}

			eng := engine.NewService(st, metrics).WithBudgetLimits(engine.BudgetLimits{
				MaxRunCostUSD:    maxRunCost,
				MaxMatterCostUSD: maxMatterCost,
				MaxDailyCostUSD:  maxDailyCost,
			})
			effectiveSecureCookie := secureCookie
			if !cmd.Flags().Changed("secure-cookie") && !isLoopbackListenAddr(listenAddr) {
				effectiveSecureCookie = true
				obs.Logger(ctx).Info("non-loopback listen detected; enabling Secure session cookies by default (pass --secure-cookie=false to override)", "addr", listenAddr)
			}

			parsedProxies, err := server.ParseTrustedProxies(trustedProxies)
			if err != nil {
				return err
			}

			var sharedSecrets *vault.FileSecretStore
			if ss, ssErr := vault.OpenFileSecretStore(hubRoot); ssErr == nil {
				sharedSecrets = ss
			} else {
				obs.Logger(ctx).Error("failed to initialize vault secret store", "err", ssErr)
			}
			var chSecretPort channelSecretStore
			var domSecretPort domain.SecretStore
			if sharedSecrets != nil {
				chSecretPort = sharedSecrets
				domSecretPort = sharedSecrets
				eng.SetSecretStore(domSecretPort)
			}
			if loadedTriageCfg != nil {
				eng.SetTriageConfig(*loadedTriageCfg)
			}
			if loadedMediaCfg != nil {
				eng.SetMediaConfig(*loadedMediaCfg)
			}
			chHost, err := newBuiltInChannelHost(home.Path, listenAddr, publicWebURL, st, auth, chSecretPort, obs.Logger(ctx))
			if err != nil {
				return fmt.Errorf("init built-in channel host: %w", err)
			}

			var sag2Idx domain.SAG2Index
			if idx, idxErr := sqlite.OpenSAG2(ctx, hubRoot.SAG2DBPath()); idxErr == nil {
				sag2Idx = idx
				defer func() {
					if closeErr := idx.Close(); closeErr != nil {
						obs.Logger(ctx).Warn("close sag2 derived index failed", "err", closeErr)
					}
				}()
			} else {
				obs.Logger(ctx).Warn("open sag2 derived index failed; falling back to linear brain scan", "err", idxErr)
			}

			srv := server.New(server.Config{
				HubID:             hubRoot.HubID,
				ListenAddr:        listenAddr,
				PublicWebURL:      publicWebURL,
				SecureCookie:      effectiveSecureCookie,
				MetricsAdminTok:   metricsToken,
				AllowStdioMCP:     allowStdioMCP,
				TrustedProxies:    parsedProxies,
				SecretStore:       domSecretPort,
				SAG2Index:         sag2Idx,
				Channels:          chHost,
				SettingsPersister: hubSettingsPersister{hubRoot: hubRoot},
			}, hubRoot, st, eng, auth, metrics, tracer)
			if sag2Idx != nil {
				if stInfo, sErr := eng.RebuildSAG2Index(ctx, domain.DefaultAuthScope()); sErr != nil {
					obs.Logger(ctx).Warn("initial sag2 index sync failed", "err", sErr)
				} else {
					obs.Logger(ctx).Info("sag2 derived index ready", "docs", stInfo.IndexedDocs, "chunks", stInfo.IndexedChunks)
				}
			}
			if err := srv.NodeHub().ResetStaleOnlineState(ctx, domain.DefaultAuthScope()); err != nil {
				return fmt.Errorf("reset stale node state on startup: %w", err)
			}
			if err := srv.RestoreExternalMCPServers(ctx); err != nil {
				obs.Logger(ctx).Warn("restore external mcp servers failed", "err", err)
			}
			if purged, pErr := auth.PurgeExpiredEphemeralAccessTokens(ctx, domain.DefaultAuthScope(), 24*time.Hour, 500); pErr != nil {
				obs.Logger(ctx).Warn("startup purge expired ephemeral access tokens failed", "err", pErr)
			} else if purged > 0 {
				obs.Logger(ctx).Info("purged expired ephemeral access tokens on startup", "count", purged)
			}

			worker := reactor.NewWorker(st.Outbox(), metrics).WithOnTimerDeadLetter(func(cbCtx context.Context, tm domain.Timer, errMsg string) {
				eng.RecordTimerDeadLetter(cbCtx, tm, errMsg)
				srv.PublishNotice("decision.timer.dead_letter",
					fmt.Sprintf("定时任务 %s（%s）多次失败已停止自动重试：%s", tm.ID, tm.Kind, errMsg))
			})
			worker.RegisterOutboxHandler(engine.OutboxTopicNodeStartRun, srv.NodeHub().HandleStartRunOutbox)
			worker.RegisterOutboxHandler(engine.OutboxTopicNodeCancelRun, srv.NodeHub().HandleCancelRunOutbox)
			worker.RegisterOutboxHandler(engine.OutboxTopicNodeResolvePermission, srv.NodeHub().HandleResolvePermissionOutbox)
			worker.RegisterOutboxHandler(engine.OutboxGoalResume, eng.HandleGoalResume)
			worker.RegisterOutboxHandler(engine.OutboxGoalChanged, srv.HandleGoalChanged)
			worker.RegisterOutboxHandler(engine.OutboxInboxChanged, srv.HandleInboxChanged)
			worker.RegisterOutboxHandler(engine.OutboxThreadUpdate, srv.HandleThreadUpdate)
			worker.RegisterOutboxHandler(engine.OutboxWorkspaceChanged, srv.HandleWorkspaceChanged)
			worker.RegisterOutboxHandler(engine.OutboxAgentDispatch, srv.HandleAgentDispatch)
			worker.RegisterOutboxHandler(engine.OutboxProfileRefresh, eng.HandleProfileRefresh)
			worker.RegisterOutboxHandler(engine.OutboxTopicRunTerminal, eng.HandleRunTerminalOutbox)
			worker.RegisterOutboxHandler(engine.OutboxTopicMatterMilestone, eng.HandleMatterMilestoneOutbox)
			worker.RegisterTimerHandler(engine.TimerKindThreadWakeup, eng.HandleThreadWakeupTimer)

			supervisor := reactor.NewSupervisor(st, eng, metrics, reactor.SupervisorConfig{
				OnSystemNotice: srv.PublishNotice,
			})

			workCtx, cancelWork := context.WithCancel(ctx)
			workDone := make(chan struct{})
			go func() {
				defer close(workDone)
				if runErr := worker.Run(workCtx); runErr != nil && !errors.Is(runErr, context.Canceled) {
					obs.Logger(ctx).Error("reactor worker stopped with error", "err", runErr)
				}
			}()
			supDone := make(chan struct{})
			go func() {
				defer close(supDone)
				if runErr := supervisor.Run(workCtx, domain.DefaultAuthScope()); runErr != nil && !errors.Is(runErr, context.Canceled) {
					obs.Logger(ctx).Error("active supervisor stopped with error", "err", runErr)
				}
			}()
			gcDone := make(chan struct{})
			go func() {
				defer close(gcDone)
				gcTicker := time.NewTicker(time.Hour)
				defer gcTicker.Stop()
				profileTicker := time.NewTicker(engine.DefaultRepoProfileInterval)
				defer profileTicker.Stop()
				for {
					select {
					case <-workCtx.Done():
						return
					case <-gcTicker.C:
						if removed := eng.PruneExpiredDraftArtifacts(workCtx, 100); removed > 0 {
							obs.Logger(ctx).Info("pruned expired draft attachments", "count", removed)
						}
						if prunedCards, cErr := st.Routing().PruneSettledChannelLiveCards(workCtx, time.Now().UTC().Add(-7*24*time.Hour)); cErr != nil {
							obs.Logger(ctx).Warn("periodic prune settled channel live cards failed", "err", cErr)
						} else if prunedCards > 0 {
							obs.Logger(ctx).Info("pruned settled channel live cards", "count", prunedCards)
						}
						if archivedCand, aErr := eng.ArchiveIdleSingleTurnChannelThreads(workCtx, domain.DefaultAuthScope(), time.Now().UTC()); aErr != nil {
							obs.Logger(ctx).Warn("periodic archive idle single-turn channel threads failed", "err", aErr)
						} else if archivedCand > 0 {
							obs.Logger(ctx).Info("archived idle single-turn channel threads", "count", archivedCand)
						}
						if purged, pErr := auth.PurgeExpiredEphemeralAccessTokens(workCtx, domain.DefaultAuthScope(), 24*time.Hour, 500); pErr != nil {
							obs.Logger(ctx).Warn("periodic purge expired ephemeral access tokens failed", "err", pErr)
						} else if purged > 0 {
							obs.Logger(ctx).Info("purged expired ephemeral access tokens", "count", purged)
						}
						if optErr := st.Optimize(workCtx); optErr != nil {
							obs.Logger(ctx).Warn("periodic sqlite pragma optimize failed", "err", optErr)
						}
					case <-profileTicker.C:
						refreshed, skipped, failed := eng.SweepRepositoryProfiles(workCtx, domain.DefaultAuthScope())
						obs.Logger(ctx).Info("periodic repository profile sweep finished",
							"refreshed", refreshed, "skipped", skipped, "failed", failed)
					}
				}
			}()

			httpSrv := &http.Server{
				Addr:              listenAddr,
				Handler:           srv.Handler(),
				BaseContext:       func(net.Listener) context.Context { return ctx },
				ReadHeaderTimeout: 10 * time.Second,
			}

			var lc net.ListenConfig
			ln, err := lc.Listen(ctx, "tcp", listenAddr)
			if err != nil {
				cancelWork()
				<-workDone
				<-supDone
				<-gcDone
				srv.Close()
				return fmt.Errorf("listen %s: %w", listenAddr, err)
			}

			errCh := make(chan error, 1)
			go func() {
				obs.Logger(ctx).Info("alex hub listening", "hub_id", hubRoot.HubID, "addr", ln.Addr().String(), "home", hubRoot.BasePath)
				if serveErr := httpSrv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
					errCh <- serveErr
				}
				close(errCh)
			}()

			// Start enabled built-in managed channel plugins after TCP socket is bound so
			// loopback HubClient connections succeed immediately.
			chHost.StartAll(workCtx, domain.DefaultAuthScope())

			select {
			case <-ctx.Done():
				obs.Logger(ctx).Info("alex hub shutting down gracefully")
				chHost.StopAll()
				cancelWork()
				<-workDone
				<-supDone
				<-gcDone
				srv.Close()
				shutCtx, cancelShut := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancelShut()
				return httpSrv.Shutdown(shutCtx)
			case serveErr := <-errCh:
				chHost.StopAll()
				cancelWork()
				<-workDone
				<-supDone
				srv.Close()
				return serveErr
			}
		},
	}
	cmd.Flags().StringVar(&hubID, "hub-id", fsroot.DefaultHubID, "Hub instance ID under $ALEX_HOME/hubs/<hub-id>")
	cmd.Flags().StringVar(&listenAddr, "listen", defaultHubListenAddr, "HTTP/WSS listen address")
	cmd.Flags().StringVar(&publicWebURL, "public-web-url", "", "External Web UI base URL used for deep links in channel cards (e.g. https://alex.example.com)")
	cmd.Flags().BoolVar(&secureCookie, "secure-cookie", false, "Set Secure flag on session cookies (auto-enabled on non-loopback listen)")
	cmd.Flags().StringVar(&metricsToken, "metrics-token", "", "Bearer token required for /metrics access (enforced on all interfaces when set)")
	cmd.Flags().StringSliceVar(&trustedProxies, "trusted-proxy", nil, "Trusted reverse-proxy IP/CIDR whose X-Forwarded-* headers are honored (repeatable)")
	cmd.Flags().BoolVar(&allowStdioMCP, "allow-stdio-mcp", false, "Allow Hub to spawn local stdio MCP server subprocesses via API (disabled by default)")
	cmd.Flags().BoolVar(&bootstrapToken, "bootstrap-token", false, "Issue and print a fresh owner access token on startup")
	cmd.Flags().Float64Var(&maxRunCost, "max-run-cost", 0, "Hard per-Run cost cap in USD (0 disables)")
	cmd.Flags().Float64Var(&maxMatterCost, "max-matter-cost", 0, "Default hard per-Matter cost cap in USD (0 disables)")
	cmd.Flags().Float64Var(&maxDailyCost, "max-daily-cost", 0, "Hard global daily cost cap in USD (0 disables)")
	return cmd
}

func newNodeCmd(homeOverride *string) *cobra.Command {
	var (
		nodeID          string
		nodeName        string
		hubRef          string
		hubURL          string
		nodeToken       string
		pairToken       string
		labelsRaw       []string
		slots           int
		mockSteps       int
		mockInterval    time.Duration
		heartbeatFreq   time.Duration
		maxRunToolSteps int
		maxRunDuration  time.Duration
		disableBox      bool
		extraPaths      []string
	)
	cmd := &cobra.Command{
		Use:   "node",
		Short: "Run an Alex execution Node connecting outbound to a Hub over WS/WSS",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			ctx = obs.WithLogger(ctx, obs.NewLogger(os.Stderr, slog.LevelInfo))

			home, err := fsroot.ResolveHome(*homeOverride)
			if err != nil {
				return err
			}
			nodeRoot, err := home.OpenNode(nodeID, true)
			if err != nil {
				return err
			}
			defer func() {
				if closeErr := nodeRoot.Close(); closeErr != nil {
					obs.Logger(ctx).Warn("close node root failed", "err", closeErr)
				}
			}()

			fileCfg, hasFileCfg, err := node.LoadFileConfig(nodeRoot)
			if err != nil {
				return err
			}
			if hasFileCfg {
				if hubURL == "" {
					hubURL = fileCfg.FindHubURL(hubRef)
				}
				if nodeName == "" {
					nodeName = fileCfg.Name
				}
				if !cmd.Flags().Changed("slots") && fileCfg.CapacitySlots > 0 {
					slots = fileCfg.CapacitySlots
				}
				if !cmd.Flags().Changed("no-sandbox") && fileCfg.NoSandbox {
					disableBox = true
				}
				if !cmd.Flags().Changed("max-run-tool-steps") && fileCfg.MaxRunToolSteps > 0 {
					maxRunToolSteps = fileCfg.MaxRunToolSteps
				}
				if !cmd.Flags().Changed("max-run-duration") && fileCfg.MaxRunDurationMinutes > 0 {
					maxRunDuration = time.Duration(fileCfg.MaxRunDurationMinutes) * time.Minute
				}
				extraPaths = append(append([]string(nil), fileCfg.ExtraPath...), extraPaths...)
			}
			if hubURL == "" {
				return errors.New("--hub-url is required (or declare [[hubs]] in $ALEX_HOME/nodes/<node_id>/node.toml)")
			}

			scope, err := nodeRoot.EnsureHubScope(hubRef)
			if err != nil {
				return err
			}

			credRelPath := filepath.Join("hubs", hubRef, "creds", "node.token")
			if nodeToken == "" && pairToken != "" {
				exchanged, err := exchangePairingTokenHTTP(ctx, hubURL, pairToken, nodeRoot.NodeID)
				if err != nil {
					return err
				}
				nodeToken = exchanged
				if err := nodeRoot.WriteAtomic(credRelPath, []byte(nodeToken), 0o600); err != nil {
					return fmt.Errorf("save node credential: %w", err)
				}
				obs.Logger(ctx).Info("node paired and saved revocable credential", "node_id", nodeRoot.NodeID, "hub_ref", hubRef)
			}
			if nodeToken == "" {
				raw, err := nodeRoot.Root.ReadFile(credRelPath)
				if err != nil {
					return fmt.Errorf("missing node credential (pass --pair-token or --token): %w", err)
				}
				nodeToken = strings.TrimSpace(string(raw))
			}

			journal, err := node.OpenJournal(ctx, scope.JournalDBPath)
			if err != nil {
				return err
			}
			defer func() {
				if closeErr := journal.Close(); closeErr != nil {
					obs.Logger(ctx).Warn("close local journal failed", "err", closeErr)
				}
			}()

			labels := make(map[string]string)
			maps.Copy(labels, fileCfg.Labels)
			maps.Copy(labels, parseLabels(labelsRaw))
			if nodeName == "" {
				if hn, hErr := os.Hostname(); hErr == nil && hn != "" {
					nodeName = hn
				} else {
					nodeName = nodeRoot.NodeID
				}
			}
			wsURL := toWSURL(hubURL)

			// Build sandbox deny list: own creds/journal/principals/node.toml (sibling hubs & nodes
			// are also discovered dynamically on every Run inside driver.NewOSExecWrapper).
			denyPaths := []string{
				scope.CredsPath,
				filepath.Dir(scope.JournalDBPath),
				filepath.Join(nodeRoot.BasePath, "hubs", hubRef, "manifests"),
				filepath.Join(nodeRoot.BasePath, "hubs", hubRef, "principals"),
				filepath.Join(nodeRoot.BasePath, "node.toml"),
			}

			var wrap driver.ExecWrapper
			if !disableBox {
				wrap = driver.NewOSExecWrapper(driver.SandboxConfig{
					AlexHome:          home.Path,
					NodeID:            nodeRoot.NodeID,
					HubRef:            hubRef,
					WorkspacesRoot:    scope.WorkspacesPath,
					ManagedReposRoot:  scope.ReposPath,
					AllowedWriteRoots: fileCfg.AllowedWriteRoots,
					DenyPaths:         denyPaths,
					HarnessStatePaths: append(driver.DefaultHarnessStatePaths(), driver.FilterExtraStatePaths(fileCfg.SandboxWritablePaths, home.Path)...),
					ToolchainCacheDir: scope.ToolchainCache,
				})
			}

			profiles := fileCfg.Harnesses
			if len(profiles) == 0 {
				profiles = driver.DefaultProfiles()
			}
			drivers, descriptors := driver.DiscoverAvailable(ctx, profiles, extraPaths, wrap)
			drivers["mock"] = driver.NewMockDriver(mockSteps, mockInterval)
			hasMockDesc := false
			for _, d := range descriptors {
				if d.ID == "mock" {
					hasMockDesc = true
					break
				}
			}
			if !hasMockDesc {
				descriptors = append(descriptors, driver.DefaultDescriptorForProfile(ctx, driver.InstanceProfile{ID: "mock", Kind: "mock"}))
			}
			harnessNames := make([]string, 0, len(drivers))
			for name := range drivers {
				harnessNames = append(harnessNames, name)
			}
			quotaPools := make(map[string]string)
			resolvedProfiles := make([]driver.InstanceProfile, 0, len(profiles))
			for _, p := range profiles {
				if _, ok := drivers[p.ID]; !ok {
					continue
				}
				if p.QuotaPool != "" {
					quotaPools[p.ID] = p.QuotaPool
				}
				if p.Kind != "mock" {
					if bin, err := driver.ResolveBinary(p.Binary, extraPaths); err == nil {
						p.Binary = bin
					}
					resolvedProfiles = append(resolvedProfiles, p)
				}
			}
			var minDisk int64
			if fileCfg.MinDiskFreeGB > 0 {
				minDisk = fileCfg.MinDiskFreeGB * 1024 * 1024 * 1024
			}
			agent := node.NewAgent(node.Config{
				NodeID:             nodeRoot.NodeID,
				NodeName:           nodeName,
				HubRef:             hubRef,
				HubWSURL:           wsURL,
				NodeToken:          nodeToken,
				Labels:             labels,
				HarnessInstances:   harnessNames,
				HarnessDescriptors: descriptors,
				HarnessProfiles:    resolvedProfiles,
				HarnessQuotaPools:  quotaPools,
				CapacitySlots:      slots,
				AlexHome:           home.Path,
				WorkspacesDir:      scope.WorkspacesPath,
				ReposDir:           scope.ReposPath,
				RuntimeRunsDir:     filepath.Join(nodeRoot.BasePath, "runtime", "runs"),
				MinDiskFreeBytes:   minDisk,
				HeartbeatInterval:  heartbeatFreq,
				MaxRunToolSteps:    maxRunToolSteps,
				MaxRunDuration:     maxRunDuration,
			}, journal, drivers)

			obs.Logger(ctx).Info("alex node starting", "node_id", nodeRoot.NodeID, "hub_ws", wsURL, "labels", labels, "harnesses", harnessNames, "config_loaded", hasFileCfg)
			err = agent.Run(ctx)
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		},
	}
	cmd.Flags().StringVar(&nodeID, "node-id", fsroot.DefaultNodeID, "Node instance ID under $ALEX_HOME/nodes/<node-id>")
	cmd.Flags().StringVar(&nodeName, "name", "", "Human-readable node name (defaults to node.toml or hostname)")
	cmd.Flags().StringVar(&hubRef, "hub-ref", fsroot.DefaultHubID, "Local isolation namespace for this Hub")
	cmd.Flags().StringVar(&hubURL, "hub-url", "", "Hub base URL (defaults to node.toml [[hubs]] entry)")
	cmd.Flags().StringVar(&nodeToken, "token", "", "Existing per-node credential token")
	cmd.Flags().StringVar(&pairToken, "pair-token", "", "Single-use pairing token from 'alex pair'")
	cmd.Flags().StringSliceVar(&labelsRaw, "label", nil, "Capability label key=value (repeatable)")
	cmd.Flags().IntVar(&slots, "slots", 0, "Concurrent execution slot capacity (0 = auto-compute from host CPU and RAM)")
	cmd.Flags().IntVar(&mockSteps, "mock-steps", 4, "Simulated steps for the M0 mock driver")
	cmd.Flags().DurationVar(&mockInterval, "mock-interval", 500*time.Millisecond, "Interval per simulated mock step")
	cmd.Flags().DurationVar(&heartbeatFreq, "heartbeat", 3*time.Second, "Node vitals heartbeat interval")
	cmd.Flags().IntVar(&maxRunToolSteps, "max-run-tool-steps", 0, "Hard cap on completed tool steps per Run (0 = node.toml or default 800)")
	cmd.Flags().DurationVar(&maxRunDuration, "max-run-duration", 0, "Hard cap on active wall-clock duration per Run excluding human approval wait (0 = node.toml or default 4h)")
	cmd.Flags().BoolVar(&disableBox, "no-sandbox", false, "Disable OS Seatbelt/bwrap confinement (debugging only)")
	cmd.Flags().StringSliceVar(&extraPaths, "extra-path", nil, "Additional binary search directories (repeatable)")
	cmd.AddCommand(newNodeInitCmd(homeOverride))
	return cmd
}

func newNodeInitCmd(homeOverride *string) *cobra.Command {
	var (
		nodeID    string
		nodeName  string
		hubRef    string
		hubURL    string
		labelsRaw []string
		slots     int
	)
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Write a starter $ALEX_HOME/nodes/<node_id>/node.toml configuration file",
		RunE: func(_ *cobra.Command, _ []string) error {
			home, err := fsroot.ResolveHome(*homeOverride)
			if err != nil {
				return err
			}
			nodeRoot, err := home.OpenNode(nodeID, false)
			if err != nil {
				return err
			}
			defer func() {
				if closeErr := nodeRoot.Close(); closeErr != nil {
					fmt.Fprintf(os.Stderr, "close node root: %v\n", closeErr)
				}
			}()
			if nodeName == "" {
				if hn, hErr := os.Hostname(); hErr == nil && hn != "" {
					nodeName = hn
				} else {
					nodeName = nodeRoot.NodeID
				}
			}
			var hubs []node.HubTargetConfig
			if hubURL != "" {
				hubs = append(hubs, node.HubTargetConfig{HubRef: hubRef, HubURL: hubURL})
			}
			cfg := node.FileConfig{
				NodeID:        nodeRoot.NodeID,
				Name:          nodeName,
				CapacitySlots: slots,
				MinDiskFreeGB: 5,
				ExtraPath:     []string{"/opt/homebrew/bin", "/usr/local/bin", "~/.local/bin"},
				Labels:        parseLabels(labelsRaw),
				Hubs:          hubs,
				Harnesses:     driver.DefaultProfiles(),
			}
			if err := node.SaveFileConfig(nodeRoot, cfg); err != nil {
				return err
			}
			_, err = fmt.Fprintf(os.Stdout, "Wrote %s\n", filepath.Join(nodeRoot.BasePath, "node.toml"))
			return err
		},
	}
	cmd.Flags().StringVar(&nodeID, "node-id", fsroot.DefaultNodeID, "Node instance ID")
	cmd.Flags().StringVar(&nodeName, "name", "", "Human-readable node name")
	cmd.Flags().StringVar(&hubRef, "hub-ref", fsroot.DefaultHubID, "Hub isolation namespace")
	cmd.Flags().StringVar(&hubURL, "hub-url", defaultHubURL, "Hub base URL")
	cmd.Flags().StringSliceVar(&labelsRaw, "label", nil, "Capability label key=value")
	cmd.Flags().IntVar(&slots, "slots", 0, "Concurrent execution slot capacity (0 = auto-compute from host CPU and RAM)")
	return cmd
}

func newPairCmd(homeOverride *string) *cobra.Command {
	var (
		hubID    string
		nodeName string
		ttl      time.Duration
	)
	cmd := &cobra.Command{
		Use:   "pair",
		Short: "Create a single-use Node pairing token in the local Hub database",
		RunE: func(cmd *cobra.Command, _ []string) (retErr error) {
			home, err := fsroot.ResolveHome(*homeOverride)
			if err != nil {
				return err
			}
			hubRoot, err := home.OpenHub(hubID, false)
			if err != nil {
				return err
			}
			defer func() { retErr = errors.Join(retErr, hubRoot.Close()) }()

			st, err := sqlite.Open(cmd.Context(), hubRoot.DBPath(), obs.NewMetrics())
			if err != nil {
				return err
			}
			defer func() { retErr = errors.Join(retErr, st.Close()) }()

			auth := vault.NewAuthService(st.Auth())
			tok, exp, err := auth.CreatePairingToken(cmd.Context(), domain.DefaultAuthScope(), nodeName, ttl)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(os.Stdout, "ALEX_PAIRING_TOKEN=%s\nEXPIRES_AT=%s\n", tok, exp.Format(time.RFC3339))
			return err
		},
	}
	cmd.Flags().StringVar(&hubID, "hub-id", fsroot.DefaultHubID, "Hub instance ID")
	cmd.Flags().StringVar(&nodeName, "name", "remote-node", "Target Node name")
	cmd.Flags().DurationVar(&ttl, "ttl", 10*time.Minute, "Pairing token lifetime")
	return cmd
}

func newInspectCmd(homeOverride *string) *cobra.Command {
	var hubID string
	cmd := &cobra.Command{
		Use:   "inspect <run-id>",
		Short: "Render the offline millisecond causal timeline for a Run",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) (retErr error) {
			home, err := fsroot.ResolveHome(*homeOverride)
			if err != nil {
				return err
			}
			hubRoot, err := home.OpenHub(hubID, false)
			if err != nil {
				return err
			}
			defer func() { retErr = errors.Join(retErr, hubRoot.Close()) }()

			st, err := sqlite.Open(cmd.Context(), hubRoot.DBPath(), obs.NewMetrics())
			if err != nil {
				return err
			}
			defer func() { retErr = errors.Join(retErr, st.Close()) }()

			eng := engine.NewService(st, obs.NewMetrics())
			run, events, err := eng.InspectRun(cmd.Context(), domain.DefaultAuthScope(), args[0])
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(os.Stdout, "RUN %s state=%s node=%s harness=%s acked_seq=%d trace_id=%s\n",
				run.ID, run.State, run.NodeID, run.HarnessInstanceID, run.LastAckedSeq, run.TraceID); err != nil {
				return err
			}
			for _, ev := range events {
				if _, err := fmt.Fprintf(os.Stdout, "  %s [%s] (%s) %s\n",
					ev.OccurredAt.Format(time.RFC3339Nano), ev.Kind, ev.Source, ev.Summary); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&hubID, "hub-id", fsroot.DefaultHubID, "Hub instance ID")
	return cmd
}

func newBackupCmd(homeOverride *string) *cobra.Command {
	var (
		hubID          string
		dest           string
		includeHistory bool
	)
	cmd := &cobra.Command{
		Use:   "backup",
		Short: "Archive one Hub or export a database-only SQLite snapshot",
		Long:  "Archive one Hub's database, configuration, Brain, Vault and published pages. Archives are sensitive and not encrypted. Node files and external keys are excluded.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) (retErr error) {
			if includeHistory && strings.HasSuffix(strings.ToLower(dest), ".db") {
				return fmt.Errorf("--include-history requires a tar.gz archive: %w", domain.ErrInvalidInput)
			}
			home, err := fsroot.ResolveHome(*homeOverride)
			if err != nil {
				return err
			}
			hubRoot, err := home.OpenHub(hubID, false)
			if err != nil {
				return err
			}
			defer func() { retErr = errors.Join(retErr, hubRoot.Close()) }()

			st, err := sqlite.Open(cmd.Context(), hubRoot.DBPath(), obs.NewMetrics())
			if err != nil {
				return err
			}
			defer func() { retErr = errors.Join(retErr, st.Close()) }()

			if dest == "" {
				dest = filepath.Join(hubRoot.BasePath, "db", "backups", fmt.Sprintf("alex-%s.tar.gz", time.Now().UTC().Format("20060102T150405Z")))
			}
			if strings.HasSuffix(strings.ToLower(dest), ".db") {
				if err := st.BackupTo(cmd.Context(), dest); err != nil {
					return err
				}
			} else {
				if err := createHubBackupArchive(cmd.Context(), hubRoot, st, dest, includeHistory); err != nil {
					return err
				}
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "BACKUP_PATH=%s\n", dest)
			return err
		},
	}
	cmd.Flags().StringVar(&hubID, "hub-id", fsroot.DefaultHubID, "Hub instance ID")
	cmd.Flags().StringVar(&dest, "dest", "", "Archive destination (.db exports only the SQLite database)")
	cmd.Flags().BoolVar(&includeHistory, "include-history", false, "Include retained attachments, artifacts and raw run transcripts in the archive")
	return cmd
}

func exchangePairingTokenHTTP(ctx context.Context, hubURL, pairToken, nodeID string) (_ string, retErr error) {
	base := strings.TrimRight(hubURL, "/")
	payload, err := json.Marshal(openapi.ExchangePairingTokenRequest{
		PairingToken: pairToken,
		NodeId:       nodeID,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/nodes/pair/exchange", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("exchange pairing token: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, resp.Body.Close()) }()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("pairing exchange rejected (%d): %s", resp.StatusCode, buf.String())
	}
	var out openapi.ExchangePairingTokenResponse
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		return "", err
	}
	return out.NodeToken, nil
}

func parseLabels(items []string) map[string]string {
	out := make(map[string]string, len(items))
	for _, kv := range items {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.TrimSpace(k) != "" {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

func toWSURL(hubURL string) string {
	base := strings.TrimRight(hubURL, "/")
	switch {
	case strings.HasPrefix(base, "https://"):
		return "wss://" + strings.TrimPrefix(base, "https://") + "/ws/node"
	case strings.HasPrefix(base, "http://"):
		return "ws://" + strings.TrimPrefix(base, "http://") + "/ws/node"
	case strings.HasPrefix(base, "ws://") || strings.HasPrefix(base, "wss://"):
		return base + "/ws/node"
	default:
		return "ws://" + base + "/ws/node"
	}
}

func isLoopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
