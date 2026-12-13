package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store/fsroot"
)

const (
	defaultLocalBinRel        = ".local/bin/alex"
	defaultRemoteBinPath      = "$HOME/.local/bin/alex"
	defaultDeployConfigName   = "deploy.toml"
	defaultHealthzURL         = defaultHubURL + "/healthz"
	defaultHealthzTimeout     = 30 * time.Second
	defaultHealthzPollDelay   = 500 * time.Millisecond
	defaultNodeOnlineTimeout  = 25 * time.Second
	defaultNodeOnlinePoll     = 1 * time.Second
	defaultUpgradeHTTPTimeout = 5 * time.Second
	envCodesignIdentity       = "ALEX_CODESIGN_IDENTITY"
	darwinCodesignIdentifier  = "io.github.open-alex.alex"
	envHubToken               = "ALEX_HUB_TOKEN"
	execFileMode              = 0o755
	dirFileMode               = 0o755
	maxHealthzBodyBytes       = 64 * 1024
	maxNodesAPIBodyBytes      = 2 * 1024 * 1024
)

type serviceManagerKind string

const (
	serviceManagerAuto        serviceManagerKind = "auto"
	serviceManagerLaunchd     serviceManagerKind = "launchd"
	serviceManagerSystemdUser serviceManagerKind = "systemd-user"
	serviceManagerSystemd     serviceManagerKind = "systemd"
)

// upgradeFileConfig defines the optional local (untracked) TOML configuration for `alex upgrade`.
// Never commit host-specific deploy.toml files to version control.
type upgradeFileConfig struct {
	Bin              string             `toml:"bin"`
	Repo             string             `toml:"repo"`
	CodesignIdentity string             `toml:"codesign_identity"`
	Services         []string           `toml:"services"`
	HealthzURL       string             `toml:"healthz_url"`
	HealthzTimeout   string             `toml:"healthz_timeout"`
	HubURL           string             `toml:"hub_url"`
	HubToken         string             `toml:"hub_token"`
	Remotes          []remoteNodeConfig `toml:"remotes"`
}

// remoteNodeConfig describes one remote Node target for rolling upgrade over SSH.
type remoteNodeConfig struct {
	Name             string             `toml:"name"`
	SSH              string             `toml:"ssh"`
	Platform         string             `toml:"platform"` // e.g. "linux/amd64" or "darwin/arm64"
	Bin              string             `toml:"bin"`
	Service          string             `toml:"service"`
	Manager          serviceManagerKind `toml:"manager"`
	NodeID           string             `toml:"node_id"`
	CodesignIdentity string             `toml:"codesign_identity"`
}

type upgradeOptions struct {
	homeOverride     string
	configPath       string
	repoDir          string
	binPath          string
	codesignIdentity string
	services         []string
	skipWeb          bool
	skipLocal        bool
	localOnly        bool
	noRestart        bool
	dryRun           bool
	healthzURL       string
	healthzTimeout   time.Duration
	hubURL           string
	hubToken         string
	remotes          []remoteNodeConfig
}

type cmdRequest struct {
	Name string
	Args []string
	Dir  string
	Env  []string
}

type cmdRunner interface {
	Run(ctx context.Context, req cmdRequest) ([]byte, error)
}

type execCmdRunner struct{}

func (execCmdRunner) Run(ctx context.Context, req cmdRequest) ([]byte, error) {
	cmd := exec.CommandContext(ctx, req.Name, req.Args...)
	if req.Dir != "" {
		cmd.Dir = req.Dir
	}
	if len(req.Env) > 0 {
		cmd.Env = append(os.Environ(), req.Env...)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		trimmed := strings.TrimSpace(out.String())
		if trimmed != "" {
			return out.Bytes(), fmt.Errorf("%s %s: %w: %s", req.Name, strings.Join(req.Args, " "), err, trimmed)
		}
		return out.Bytes(), fmt.Errorf("%s %s: %w", req.Name, strings.Join(req.Args, " "), err)
	}
	return out.Bytes(), nil
}

type upgradeDeps struct {
	// Supplied only by a trusted independent Alex executor, never flags, environment or repository files.
	delivery       *localDelivery
	runner         cmdRunner
	httpClient     *http.Client
	goos           string
	goarch         string
	uid            int
	userHomeDir    func() (string, error)
	readDir        func(string) ([]os.DirEntry, error)
	now            func() time.Time
	sleep          func(context.Context, time.Duration) error
	healthzPoll    time.Duration
	nodeOnlinePoll time.Duration
	nodeTimeout    time.Duration
	out            io.Writer
}

func defaultUpgradeDeps(out io.Writer) upgradeDeps {
	return upgradeDeps{
		runner:         execCmdRunner{},
		httpClient:     &http.Client{Timeout: defaultUpgradeHTTPTimeout},
		goos:           runtime.GOOS,
		goarch:         runtime.GOARCH,
		uid:            os.Getuid(),
		userHomeDir:    os.UserHomeDir,
		readDir:        os.ReadDir,
		now:            time.Now,
		sleep:          sleepWithContext,
		healthzPoll:    defaultHealthzPollDelay,
		nodeOnlinePoll: defaultNodeOnlinePoll,
		nodeTimeout:    defaultNodeOnlineTimeout,
		out:            out,
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

const upgradeLongHelp = `Build Alex from source, atomically replace the local binary, restart local
launchd (macOS) or systemd --user (Linux) services, verify /healthz readiness,
and optionally roll out cross-compiled binaries to configured remote Nodes.

macOS Code Signing (avoiding repeated Local Network permission prompts):
  Ad-hoc rebuilt binaries change their CDHash on every compile, which causes
  macOS to re-prompt for Local Network access. Create a persistent local
  self-signed Code Signing certificate once:
    1. Open Keychain Access -> Certificate Assistant -> Create a Certificate...
    2. Name: "Alex Local Codesign" (or any stable label)
    3. Identity Type: Self Signed Root, Certificate Type: Code Signing
    4. Pass --codesign-identity "Alex Local Codesign" or export
       ALEX_CODESIGN_IDENTITY="Alex Local Codesign" (or set codesign_identity
       in $ALEX_HOME/deploy.toml).

Remote Rolling Upgrade Config ($ALEX_HOME/deploy.toml, never commit to git):
  bin = "~/.local/bin/alex"
  codesign_identity = "Alex Local Codesign"
  healthz_url = "http://127.0.0.1:9740/healthz"

  [[remotes]]
  name = "worker-linux"
  ssh = "ops@node1.example.com"
  platform = "linux/amd64"
  bin = "/home/ops/.local/bin/alex"
  service = "alex-node.service"
  manager = "systemd-user"
  node_id = "worker-linux"

Or pass inline --remote flags:
  alex upgrade --remote ssh=ops@node1.example.com,platform=linux/amd64,service=alex-node.service`

func newUpgradeCmd(homeOverride *string) *cobra.Command {
	var (
		observeNode string
		handoff     bool
		opts        upgradeOptions
		remoteSpecs []string
	)
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Atomically build, sign, restart local services, and roll out upgrades to remote Nodes",
		Long:  upgradeLongHelp,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if handoff || cmd.Flags().Changed("observe-node") {
				if handoff && cmd.Flags().Changed("observe-node") {
					return errDeliveryBlocked
				}
				allowed := 2
				if cmd.Flags().Changed("repo") {
					allowed++
				}
				if !opts.localOnly || cmd.Flags().NFlag() != allowed || cmd.Flags().Changed("home") {
					return fmt.Errorf("local inspection requires --local-only and accepts only an optional --repo")
				}
				deps := defaultUpgradeDeps(cmd.OutOrStdout())
				if !handoff {
					return observeLocalDelivery(cmd.Context(), opts.repoDir, observeNode, deps, localObserver(os.Getenv(envHubToken)))
				}
				return requestLocalDelivery(cmd.Context(), opts.repoDir, deps)
			}
			if os.Getenv("ALEX_MANAGED_RUN") != "" {
				return fmt.Errorf("managed runs cannot install or restart Alex; use upgrade --local-only --handoff: %w", errDeliveryBlocked)
			}
			opts.homeOverride = *homeOverride
			resolved, err := resolveUpgradeOptions(cmd, opts, remoteSpecs, os.Getenv, os.UserHomeDir)
			if err != nil {
				return err
			}
			deps := defaultUpgradeDeps(cmd.OutOrStdout())
			return runUpgrade(cmd.Context(), resolved, deps)
		},
	}

	cmd.Flags().StringVar(&observeNode, "observe-node", "", "Read-only local Hub and Node comparison against bin/alex (requires --local-only and existing Hub identity)")
	cmd.Flags().BoolVar(&handoff, "handoff", false, "Check controlled local delivery readiness and emit a JSON receipt (requires --local-only)")
	cmd.Flags().StringVar(&opts.configPath, "config", "", "Path to local TOML deploy config (default $ALEX_HOME/deploy.toml if present)")
	cmd.Flags().StringVar(&opts.repoDir, "repo", ".", "Path to Alex source repository")
	cmd.Flags().StringVar(&opts.binPath, "bin", "", "Local target binary path (default ~/.local/bin/alex)")
	cmd.Flags().StringVar(&opts.codesignIdentity, "codesign-identity", "", "macOS codesign certificate identity (env: ALEX_CODESIGN_IDENTITY)")
	cmd.Flags().StringSliceVar(&opts.services, "services", nil, "Local launchd labels or systemd --user units to restart (auto-detected if empty)")
	cmd.Flags().BoolVar(&opts.skipWeb, "skip-web", false, "Skip rebuilding embedded web assets (pnpm --dir web run build)")
	cmd.Flags().BoolVar(&opts.localOnly, "local-only", false, "Only upgrade local services, ignoring all configured remote Nodes")
	cmd.Flags().BoolVar(&opts.skipLocal, "skip-local", false, "Skip local binary build/install/restart (only upgrade remotes)")
	cmd.Flags().BoolVar(&opts.noRestart, "no-restart", false, "Skip restarting local services and /healthz check")
	cmd.Flags().BoolVar(&opts.dryRun, "dry-run", false, "Print planned actions without modifying binaries or restarting services")
	cmd.Flags().StringVar(&opts.healthzURL, "healthz-url", defaultHealthzURL, "Local Hub /healthz URL to poll after restart")
	cmd.Flags().DurationVar(&opts.healthzTimeout, "healthz-timeout", defaultHealthzTimeout, "Maximum wait time for /healthz readiness")
	cmd.Flags().StringVar(&opts.hubURL, "hub-url", "", "Optional Hub base URL for /api/v1/nodes online check (derived from --healthz-url if empty)")
	cmd.Flags().StringVar(&opts.hubToken, "token", "", "Optional Hub bearer token for /api/v1/nodes online check (env: ALEX_HUB_TOKEN)")
	cmd.Flags().StringArrayVar(&remoteSpecs, "remote", nil, "Remote node spec: ssh=<target>,platform=<os/arch>,service=<name>[,bin=<path>][,manager=systemd-user|systemd|launchd][,node=<id>][,name=<label>][,codesign=<id>]")
	return cmd
}

func resolveUpgradeOptions(
	cmd *cobra.Command,
	cli upgradeOptions,
	remoteSpecs []string,
	getenv func(string) string,
	userHomeDir func() (string, error),
) (upgradeOptions, error) {
	if cli.localOnly && (cli.skipLocal || len(remoteSpecs) != 0 || len(cli.remotes) != 0) {
		return upgradeOptions{}, errors.New("--local-only cannot be combined with --remote or --skip-local")
	}
	resolved := cli
	cfgPath := strings.TrimSpace(cli.configPath)
	explicitConfig := cfgPath != ""
	if cfgPath == "" {
		if home, err := fsroot.ResolveHome(cli.homeOverride); err == nil {
			candidate := filepath.Join(home.Path, defaultDeployConfigName)
			if _, statErr := os.Stat(candidate); statErr == nil {
				cfgPath = candidate
			}
		}
	}

	var fileCfg upgradeFileConfig
	if cfgPath != "" {
		expandedCfg, err := expandTildePath(cfgPath, userHomeDir)
		if err != nil {
			return upgradeOptions{}, fmt.Errorf("upgrade.config_path: %w", err)
		}
		loaded, err := loadUpgradeFileConfig(expandedCfg)
		if err != nil {
			if explicitConfig || !errors.Is(err, os.ErrNotExist) {
				return upgradeOptions{}, err
			}
		} else {
			fileCfg = loaded
		}
	}

	if err := mergeUpgradeConfig(cmd, &resolved, fileCfg, getenv); err != nil {
		return upgradeOptions{}, err
	}

	for _, spec := range remoteSpecs {
		rn, err := parseRemoteNodeSpec(spec)
		if err != nil {
			return upgradeOptions{}, err
		}
		resolved.remotes = append(resolved.remotes, rn)
	}

	if resolved.binPath == "" {
		homeDir, err := userHomeDir()
		if err != nil {
			return upgradeOptions{}, fmt.Errorf("upgrade.resolve_home: %w", err)
		}
		resolved.binPath = filepath.Join(homeDir, defaultLocalBinRel)
	} else {
		expandedBin, err := expandTildePath(resolved.binPath, userHomeDir)
		if err != nil {
			return upgradeOptions{}, fmt.Errorf("upgrade.bin_path: %w", err)
		}
		resolved.binPath = expandedBin
	}

	expandedRepo, err := expandTildePath(resolved.repoDir, userHomeDir)
	if err != nil {
		return upgradeOptions{}, fmt.Errorf("upgrade.repo_dir: %w", err)
	}
	absRepo, err := filepath.Abs(expandedRepo)
	if err != nil {
		return upgradeOptions{}, fmt.Errorf("upgrade.abs_repo: %w", err)
	}
	resolved.repoDir = absRepo

	if resolved.hubURL == "" {
		resolved.hubURL = deriveHubURLFromHealthz(resolved.healthzURL)
	}
	resolved.hubURL = strings.TrimRight(strings.TrimSpace(resolved.hubURL), "/")

	for i := range resolved.remotes {
		if err := normalizeAndValidateRemote(&resolved.remotes[i]); err != nil {
			return upgradeOptions{}, err
		}
	}
	return resolved, nil
}

func mergeUpgradeConfig(
	cmd *cobra.Command,
	dst *upgradeOptions,
	fileCfg upgradeFileConfig,
	getenv func(string) string,
) error {
	flagChanged := func(name string) bool {
		return cmd != nil && cmd.Flags().Changed(name)
	}

	if !flagChanged("repo") && strings.TrimSpace(fileCfg.Repo) != "" {
		dst.repoDir = strings.TrimSpace(fileCfg.Repo)
	}
	if !flagChanged("bin") && strings.TrimSpace(fileCfg.Bin) != "" {
		dst.binPath = strings.TrimSpace(fileCfg.Bin)
	}
	if !flagChanged("codesign-identity") {
		if envID := strings.TrimSpace(getenv(envCodesignIdentity)); envID != "" {
			dst.codesignIdentity = envID
		} else if strings.TrimSpace(fileCfg.CodesignIdentity) != "" {
			dst.codesignIdentity = strings.TrimSpace(fileCfg.CodesignIdentity)
		}
	}
	if !flagChanged("services") && len(fileCfg.Services) > 0 {
		dst.services = slices.Clone(fileCfg.Services)
	}
	if !flagChanged("healthz-url") && strings.TrimSpace(fileCfg.HealthzURL) != "" {
		dst.healthzURL = strings.TrimSpace(fileCfg.HealthzURL)
	}
	if !flagChanged("healthz-timeout") && strings.TrimSpace(fileCfg.HealthzTimeout) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(fileCfg.HealthzTimeout))
		if err != nil {
			return fmt.Errorf("upgrade.config healthz_timeout %q: %w", fileCfg.HealthzTimeout, err)
		}
		dst.healthzTimeout = d
	}
	if dst.localOnly {
		return nil
	}
	if !flagChanged("hub-url") && strings.TrimSpace(fileCfg.HubURL) != "" {
		dst.hubURL = strings.TrimSpace(fileCfg.HubURL)
	}
	if !flagChanged("token") {
		if envTok := strings.TrimSpace(getenv(envHubToken)); envTok != "" {
			dst.hubToken = envTok
		} else if strings.TrimSpace(fileCfg.HubToken) != "" {
			dst.hubToken = strings.TrimSpace(fileCfg.HubToken)
		}
	}
	if len(fileCfg.Remotes) > 0 {
		dst.remotes = append(dst.remotes, fileCfg.Remotes...)
	}
	return nil
}

func loadUpgradeFileConfig(cfgPath string) (upgradeFileConfig, error) {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return upgradeFileConfig{}, fmt.Errorf("upgrade.read_config(%s): %w", cfgPath, err)
	}
	var cfg upgradeFileConfig
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		return upgradeFileConfig{}, fmt.Errorf("upgrade.parse_config(%s): %w", cfgPath, err)
	}
	return cfg, nil
}

func parseRemoteNodeSpec(spec string) (remoteNodeConfig, error) {
	var rn remoteNodeConfig
	for part := range strings.SplitSeq(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			return remoteNodeConfig{}, fmt.Errorf("upgrade.remote spec %q: expected key=value pair", part)
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		switch k {
		case "name":
			rn.Name = v
		case "ssh":
			rn.SSH = v
		case "platform", "arch":
			rn.Platform = v
		case "bin":
			rn.Bin = v
		case "service", "svc":
			rn.Service = v
		case "manager":
			rn.Manager = serviceManagerKind(strings.ToLower(v))
		case "node", "node_id":
			rn.NodeID = v
		case "codesign", "codesign_identity":
			rn.CodesignIdentity = v
		default:
			return remoteNodeConfig{}, fmt.Errorf("upgrade.remote spec: unknown key %q", k)
		}
	}
	if err := normalizeAndValidateRemote(&rn); err != nil {
		return remoteNodeConfig{}, err
	}
	return rn, nil
}

func normalizeAndValidateRemote(rn *remoteNodeConfig) error {
	rn.SSH = strings.TrimSpace(rn.SSH)
	rn.Platform = strings.ToLower(strings.TrimSpace(rn.Platform))
	rn.Service = strings.TrimSpace(rn.Service)
	rn.Bin = strings.TrimSpace(rn.Bin)
	rn.Name = strings.TrimSpace(rn.Name)
	rn.NodeID = strings.TrimSpace(rn.NodeID)
	rn.CodesignIdentity = strings.TrimSpace(rn.CodesignIdentity)

	if rn.SSH == "" {
		return errors.New("upgrade.remote: ssh target is required")
	}
	if rn.Name == "" {
		rn.Name = rn.SSH
	}
	goos, goarch, err := splitPlatform(rn.Platform)
	if err != nil {
		return fmt.Errorf("upgrade.remote(%s): %w", rn.Name, err)
	}
	rn.Platform = goos + "/" + goarch
	if rn.Service == "" {
		return fmt.Errorf("upgrade.remote(%s): service name is required", rn.Name)
	}
	if rn.Bin == "" {
		rn.Bin = defaultRemoteBinPath
	}
	if rn.Manager == "" || rn.Manager == serviceManagerAuto {
		if goos == "darwin" {
			rn.Manager = serviceManagerLaunchd
		} else {
			rn.Manager = serviceManagerSystemdUser
		}
	}
	switch rn.Manager {
	case serviceManagerAuto, serviceManagerLaunchd, serviceManagerSystemdUser, serviceManagerSystemd:
	default:
		return fmt.Errorf("upgrade.remote(%s): unsupported manager %q", rn.Name, rn.Manager)
	}
	return nil
}

func splitPlatform(platform string) (string, string, error) {
	goos, goarch, ok := strings.Cut(platform, "/")
	if !ok || goos == "" || goarch == "" {
		return "", "", fmt.Errorf("invalid platform %q (expected os/arch, e.g. linux/amd64 or darwin/arm64)", platform)
	}
	switch goos {
	case "linux", "darwin":
	default:
		return "", "", fmt.Errorf("unsupported target OS %q (supported: linux, darwin)", goos)
	}
	switch goarch {
	case "amd64", "arm64":
	default:
		return "", "", fmt.Errorf("unsupported target arch %q (supported: amd64, arm64)", goarch)
	}
	return goos, goarch, nil
}

func runUpgrade(ctx context.Context, opts upgradeOptions, deps upgradeDeps) error {
	meta := resolveBuildMetadata(ctx, opts.repoDir, deps)
	if _, err := fmt.Fprintf(deps.out, "alex upgrade: commit=%s built=%s dry_run=%t\n", meta.Commit, meta.BuildDate, opts.dryRun); err != nil {
		return err
	}

	if !opts.skipWeb {
		if err := buildWebAssets(ctx, opts, deps); err != nil {
			return err
		}
	}

	if !opts.skipLocal {
		if err := runLocalUpgrade(ctx, opts, meta, deps); err != nil {
			return err
		}
	}

	if !opts.localOnly && len(opts.remotes) > 0 {
		if err := runRemoteRollingUpgrade(ctx, opts, meta, deps); err != nil {
			return err
		}
	}
	return nil
}

type buildMetadata struct {
	Version   string
	Commit    string
	BuildDate string
}

func resolveBuildMetadata(ctx context.Context, repoDir string, deps upgradeDeps) buildMetadata {
	meta := buildMetadata{
		Version:   devVersion,
		Commit:    unknownBuild,
		BuildDate: deps.now().UTC().Format(time.RFC3339),
	}
	if out, err := deps.runner.Run(ctx, cmdRequest{
		Name: "git",
		Args: []string{"rev-parse", "--short=12", "HEAD"},
		Dir:  repoDir,
	}); err == nil {
		if rev := strings.TrimSpace(string(out)); rev != "" {
			meta.Commit = rev
		}
	}
	if out, err := deps.runner.Run(ctx, cmdRequest{
		Name: "git",
		Args: []string{"describe", "--tags", "--exact-match"},
		Dir:  repoDir,
	}); err == nil {
		if tag := strings.TrimSpace(string(out)); tag != "" {
			meta.Version = tag
		}
	}
	return meta
}

func buildLDFlags(meta buildMetadata) string {
	return fmt.Sprintf("-s -w -X main.version=%s -X main.commit=%s -X main.buildDate=%s",
		meta.Version, meta.Commit, meta.BuildDate)
}

func buildWebAssets(ctx context.Context, opts upgradeOptions, deps upgradeDeps) error {
	if _, err := fmt.Fprintln(deps.out, "[1/web] Building embedded web assets (pnpm --dir web run build)..."); err != nil {
		return err
	}
	if opts.dryRun {
		return nil
	}
	if _, err := deps.runner.Run(ctx, cmdRequest{
		Name: "pnpm",
		Args: []string{"--dir", "web", "run", "build"},
		Dir:  opts.repoDir,
	}); err != nil {
		return fmt.Errorf("upgrade.build_web: %w", err)
	}
	return nil
}

func runLocalUpgrade(ctx context.Context, opts upgradeOptions, meta buildMetadata, deps upgradeDeps) error {
	if _, err := fmt.Fprintf(deps.out, "[local] Building %s/%s binary -> %s\n", deps.goos, deps.goarch, opts.binPath); err != nil {
		return err
	}
	if opts.dryRun {
		if deps.goos == "darwin" && opts.codesignIdentity != "" {
			if _, err := fmt.Fprintf(deps.out, "[local] (dry-run) codesign --force --sign %q %s\n", opts.codesignIdentity, opts.binPath); err != nil {
				return err
			}
		}
	} else {
		if err := buildSignAndInstallLocal(ctx, opts, meta, deps); err != nil {
			return err
		}
	}

	if opts.noRestart {
		_, err := fmt.Fprintln(deps.out, "[local] Skipping service restart (--no-restart)")
		return err
	}

	services := opts.services
	if len(services) == 0 {
		detected, err := detectLocalServices(ctx, deps)
		if err != nil {
			return fmt.Errorf("upgrade.detect_services: %w", err)
		}
		services = detected
	}

	if len(services) == 0 {
		if _, err := fmt.Fprintln(deps.out, "[local] No local Alex services detected; skipping restart"); err != nil {
			return err
		}
		return nil
	}

	if err := restartLocalServices(ctx, services, opts.dryRun, deps); err != nil {
		return err
	}

	if opts.dryRun {
		_, err := fmt.Fprintf(deps.out, "[local] (dry-run) poll %s (timeout %s)\n", opts.healthzURL, opts.healthzTimeout)
		return err
	}
	return waitForHealthz(ctx, opts.healthzURL, opts.healthzTimeout, deps)
}

func buildSignAndInstallLocal(ctx context.Context, opts upgradeOptions, meta buildMetadata, deps upgradeDeps) error {
	targetDir := filepath.Dir(opts.binPath)
	if err := os.MkdirAll(targetDir, dirFileMode); err != nil {
		return fmt.Errorf("upgrade.mkdir(%s): %w", targetDir, err)
	}
	tmpFile, err := os.CreateTemp(targetDir, ".alex-upgrade-*")
	if err != nil {
		return fmt.Errorf("upgrade.mktemp(%s): %w", targetDir, err)
	}
	tmpPath := tmpFile.Name()
	if err := tmpFile.Close(); err != nil {
		return errors.Join(fmt.Errorf("upgrade.close_temp: %w", err), os.Remove(tmpPath))
	}

	committed := false
	defer func() {
		if !committed {
			if rmErr := os.Remove(tmpPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				writeUpgradeWarning(deps.out, "[local] warning: cleanup temp binary %s: %v\n", tmpPath, rmErr)
			}
		}
	}()

	if _, err := deps.runner.Run(ctx, cmdRequest{
		Name: "go",
		Args: []string{"build", "-ldflags", buildLDFlags(meta), "-o", tmpPath, "./cmd/alex"},
		Dir:  opts.repoDir,
	}); err != nil {
		return fmt.Errorf("upgrade.go_build_local: %w", err)
	}

	if err := os.Chmod(tmpPath, execFileMode); err != nil {
		return fmt.Errorf("upgrade.chmod_local: %w", err)
	}

	if deps.goos == "darwin" && opts.codesignIdentity != "" {
		if _, err := fmt.Fprintf(deps.out, "[local] Signing binary with identity %q\n", opts.codesignIdentity); err != nil {
			return err
		}
		if _, err := deps.runner.Run(ctx, cmdRequest{
			Name: "codesign",
			Args: []string{"--force", "--sign", opts.codesignIdentity, "--identifier", darwinCodesignIdentifier, tmpPath},
		}); err != nil {
			return fmt.Errorf("upgrade.codesign_local: %w", err)
		}
	}

	if err := syncFile(tmpPath); err != nil {
		return fmt.Errorf("upgrade.fsync_local: %w", err)
	}
	if err := replaceLocalBinary(tmpPath, opts.binPath); err != nil {
		return fmt.Errorf("upgrade.atomic_replace(%s): %w", opts.binPath, err)
	}
	committed = true
	_, err = fmt.Fprintf(deps.out, "[local] Atomically installed %s\n", opts.binPath)
	return err
}

// Both manual builds and verified artifacts switch by a single sibling rename.
func replaceLocalBinary(staged, target string) (retErr error) {
	if filepath.Dir(staged) != filepath.Dir(target) {
		return domain.ErrInvalidInput
	}
	root, err := os.OpenRoot(filepath.Dir(target))
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	return root.Rename(filepath.Base(staged), filepath.Base(target))
}

func syncFile(filePath string) (retErr error) {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil && retErr == nil {
			retErr = closeErr
		}
	}()
	return f.Sync()
}

func detectLocalServices(ctx context.Context, deps upgradeDeps) ([]string, error) {
	switch deps.goos {
	case "darwin":
		homeDir, err := deps.userHomeDir()
		if err != nil {
			return nil, err
		}
		entries, err := deps.readDir(filepath.Join(homeDir, "Library", "LaunchAgents"))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			return nil, err
		}
		var labels []string
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if !strings.HasSuffix(name, ".plist") {
				continue
			}
			lower := strings.ToLower(name)
			if strings.Contains(lower, "alex") {
				labels = append(labels, strings.TrimSuffix(name, ".plist"))
			}
		}
		sortServicesHubFirst(labels)
		return labels, nil

	case "linux":
		out, err := deps.runner.Run(ctx, cmdRequest{
			Name: "systemctl",
			Args: []string{"--user", "list-unit-files", "--type=service", "--no-legend"},
		})
		if err != nil {
			return nil, err
		}
		var units []string
		for line := range strings.SplitSeq(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			unit := fields[0]
			if strings.Contains(strings.ToLower(unit), "alex") {
				units = append(units, unit)
			}
		}
		sortServicesHubFirst(units)
		return units, nil

	default:
		return nil, nil
	}
}

// sortServicesHubFirst ensures Hub services restart before Node services so Nodes reconnect cleanly.
func sortServicesHubFirst(services []string) {
	slices.SortFunc(services, func(a, b string) int {
		aHub := strings.Contains(strings.ToLower(a), "hub")
		bHub := strings.Contains(strings.ToLower(b), "hub")
		if aHub != bHub {
			if aHub {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
}

func restartLocalServices(ctx context.Context, services []string, dryRun bool, deps upgradeDeps) error {
	for _, svc := range services {
		if err := restartLocalService(ctx, svc, dryRun, deps); err != nil {
			return err
		}
	}
	return nil
}

func restartLocalService(ctx context.Context, service string, dryRun bool, deps upgradeDeps) error {
	switch deps.goos {
	case "darwin":
		target := fmt.Sprintf("gui/%d/%s", deps.uid, service)
		if _, err := fmt.Fprintf(deps.out, "[local] Restarting launchd service %s\n", target); err != nil {
			return err
		}
		if dryRun {
			return nil
		}
		if _, err := deps.runner.Run(ctx, cmdRequest{
			Name: "launchctl",
			Args: []string{"kickstart", "-k", target},
		}); err != nil {
			return fmt.Errorf("upgrade.restart_launchd(%s): %w", service, err)
		}
		return nil

	case "linux":
		if _, err := fmt.Fprintf(deps.out, "[local] Restarting systemd --user service %s\n", service); err != nil {
			return err
		}
		if dryRun {
			return nil
		}
		if _, err := deps.runner.Run(ctx, cmdRequest{
			Name: "systemctl",
			Args: []string{"--user", "restart", service},
		}); err != nil {
			return fmt.Errorf("upgrade.restart_systemd(%s): %w", service, err)
		}
		return nil

	default:
		return fmt.Errorf("upgrade.restart_local: unsupported OS %q", deps.goos)
	}
}

func waitForHealthz(ctx context.Context, healthzURL string, timeout time.Duration, deps upgradeDeps) error {
	deadline := deps.now().Add(timeout)
	var lastErr error
	for {
		ok, err := probeHealthzOnce(ctx, healthzURL, deps.httpClient)
		if err == nil && ok {
			_, writeErr := fmt.Fprintf(deps.out, "[local] Hub healthy at %s\n", healthzURL)
			return writeErr
		}
		lastErr = err
		if !deps.now().Before(deadline) {
			return fmt.Errorf("upgrade.healthz(%s) timed out after %s: %w", healthzURL, timeout, lastErr)
		}
		if sleepErr := deps.sleep(ctx, deps.healthzPoll); sleepErr != nil {
			return fmt.Errorf("upgrade.healthz(%s) canceled: %w", healthzURL, sleepErr)
		}
	}
}

func probeHealthzOnce(ctx context.Context, healthzURL string, client *http.Client) (ok bool, retErr error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthzURL, nil)
	if err != nil {
		return false, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() {
		if closeErr := drainAndClose(resp.Body, maxHealthzBodyBytes); closeErr != nil && retErr == nil {
			retErr = closeErr
		}
	}()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHealthzBodyBytes))
	if err != nil {
		return false, err
	}
	var payload openapi.HealthResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return false, fmt.Errorf("decode healthz: %w", err)
	}
	if payload.Status != "ok" {
		return false, fmt.Errorf("healthz status %q", payload.Status)
	}
	return true, nil
}

func runRemoteRollingUpgrade(ctx context.Context, opts upgradeOptions, meta buildMetadata, deps upgradeDeps) error {
	stageDir, err := os.MkdirTemp("", "alex-upgrade-stage-*")
	if err != nil {
		return fmt.Errorf("upgrade.stage_dir: %w", err)
	}
	defer func() {
		if rmErr := os.RemoveAll(stageDir); rmErr != nil {
			writeUpgradeWarning(deps.out, "[remote] warning: cleanup staging dir %s: %v\n", stageDir, rmErr)
		}
	}()

	// Cross-compile once per unique (platform, codesign) artifact.
	artifacts := make(map[string]string, len(opts.remotes))
	for _, rn := range opts.remotes {
		key := rn.Platform + "|" + rn.CodesignIdentity
		if _, exists := artifacts[key]; exists {
			continue
		}
		goos, goarch, err := splitPlatform(rn.Platform)
		if err != nil {
			return err
		}
		artPath := filepath.Join(stageDir, fmt.Sprintf("alex-%s-%s-%d", goos, goarch, len(artifacts)))
		if _, err := fmt.Fprintf(deps.out, "[remote] Cross-compiling %s -> %s\n", rn.Platform, artPath); err != nil {
			return err
		}
		if !opts.dryRun {
			if _, err := deps.runner.Run(ctx, cmdRequest{
				Name: "go",
				Args: []string{"build", "-ldflags", buildLDFlags(meta), "-o", artPath, "./cmd/alex"},
				Dir:  opts.repoDir,
				Env:  []string{"GOOS=" + goos, "GOARCH=" + goarch, "CGO_ENABLED=0"},
			}); err != nil {
				return fmt.Errorf("upgrade.cross_build(%s): %w", rn.Platform, err)
			}
			if goos == "darwin" && rn.CodesignIdentity != "" && deps.goos == "darwin" {
				if _, err := deps.runner.Run(ctx, cmdRequest{
					Name: "codesign",
					Args: []string{"--force", "--sign", rn.CodesignIdentity, "--identifier", darwinCodesignIdentifier, artPath},
				}); err != nil {
					return fmt.Errorf("upgrade.codesign_remote(%s): %w", rn.Name, err)
				}
			}
		}
		artifacts[key] = artPath
	}

	for _, rn := range opts.remotes {
		key := rn.Platform + "|" + rn.CodesignIdentity
		if err := upgradeOneRemoteNode(ctx, rn, artifacts[key], meta, opts, deps); err != nil {
			return err
		}
	}
	return nil
}

func upgradeOneRemoteNode(
	ctx context.Context,
	rn remoteNodeConfig,
	localArtifact string,
	meta buildMetadata,
	opts upgradeOptions,
	deps upgradeDeps,
) error {
	if _, err := fmt.Fprintf(deps.out, "[remote:%s] Rolling upgrade via %s (%s, service=%s)\n",
		rn.Name, rn.SSH, rn.Platform, rn.Service); err != nil {
		return err
	}

	remoteDir := path.Dir(rn.Bin)
	remoteTmp := path.Join(remoteDir, fmt.Sprintf(".alex-upgrade-%d.tmp", deps.now().UnixNano()))

	if opts.dryRun {
		_, err := fmt.Fprintf(deps.out, "[remote:%s] (dry-run) scp %s -> %s:%s, atomic mv -> %s, restart %s (%s), verify version=%s\n",
			rn.Name, localArtifact, rn.SSH, remoteTmp, rn.Bin, rn.Service, rn.Manager, meta.Commit)
		return err
	}

	mkdirCmd := fmt.Sprintf("mkdir -p %s", shellQuoteRemotePath(remoteDir))
	if _, err := deps.runner.Run(ctx, cmdRequest{
		Name: "ssh",
		Args: []string{rn.SSH, mkdirCmd},
	}); err != nil {
		return fmt.Errorf("upgrade.remote_mkdir(%s): %w", rn.Name, err)
	}

	if _, err := deps.runner.Run(ctx, cmdRequest{
		Name: "scp",
		Args: []string{localArtifact, rn.SSH + ":" + scpRemotePath(remoteTmp)},
	}); err != nil {
		return fmt.Errorf("upgrade.remote_scp(%s): %w", rn.Name, err)
	}

	restartCmd, err := remoteRestartCommand(rn.Manager, rn.Service)
	if err != nil {
		return fmt.Errorf("upgrade.remote_restart_cmd(%s): %w", rn.Name, err)
	}
	swapAndRestart := fmt.Sprintf("chmod 0755 %s && mv -f %s %s && %s",
		shellQuoteRemotePath(remoteTmp),
		shellQuoteRemotePath(remoteTmp),
		shellQuoteRemotePath(rn.Bin),
		restartCmd,
	)
	if _, err := deps.runner.Run(ctx, cmdRequest{
		Name: "ssh",
		Args: []string{rn.SSH, swapAndRestart},
	}); err != nil {
		return fmt.Errorf("upgrade.remote_install_restart(%s): %w", rn.Name, err)
	}

	if err := verifyRemoteVersion(ctx, rn, meta.Commit, deps); err != nil {
		return err
	}
	if err := verifyRemoteServiceActive(ctx, rn, deps); err != nil {
		return err
	}
	if rn.NodeID != "" && opts.hubURL != "" && opts.hubToken != "" {
		if err := waitForNodeOnlineAPI(ctx, opts.hubURL, opts.hubToken, rn.NodeID, deps); err != nil {
			return fmt.Errorf("upgrade.remote_online(%s): %w", rn.Name, err)
		}
		if _, err := fmt.Fprintf(deps.out, "[remote:%s] Confirmed Hub node %q is online\n", rn.Name, rn.NodeID); err != nil {
			return err
		}
	}
	return nil
}

func remoteRestartCommand(mgr serviceManagerKind, service string) (string, error) {
	quotedSvc := shellQuote(service)
	switch mgr {
	case serviceManagerSystemdUser:
		return "systemctl --user restart " + quotedSvc, nil
	case serviceManagerSystemd:
		return "sudo systemctl restart " + quotedSvc, nil
	case serviceManagerLaunchd:
		return fmt.Sprintf("launchctl kickstart -k \"gui/$(id -u)/\"%s", quotedSvc), nil
	case serviceManagerAuto:
		return "", errors.New("service manager must be resolved before restart")
	default:
		return "", fmt.Errorf("unsupported service manager %q", mgr)
	}
}

func remoteStatusCommand(mgr serviceManagerKind, service string) (string, error) {
	quotedSvc := shellQuote(service)
	switch mgr {
	case serviceManagerSystemdUser:
		return "systemctl --user is-active " + quotedSvc, nil
	case serviceManagerSystemd:
		return "systemctl is-active " + quotedSvc, nil
	case serviceManagerLaunchd:
		return fmt.Sprintf("launchctl print \"gui/$(id -u)/\"%s >/dev/null", quotedSvc), nil
	case serviceManagerAuto:
		return "", errors.New("service manager must be resolved before status check")
	default:
		return "", fmt.Errorf("unsupported service manager %q", mgr)
	}
}

func verifyRemoteVersion(ctx context.Context, rn remoteNodeConfig, expectedCommit string, deps upgradeDeps) error {
	out, err := deps.runner.Run(ctx, cmdRequest{
		Name: "ssh",
		Args: []string{rn.SSH, shellQuoteRemotePath(rn.Bin) + " version --json"},
	})
	if err != nil {
		return fmt.Errorf("upgrade.remote_version(%s): %w", rn.Name, err)
	}
	var info versionInfo
	if err := json.Unmarshal(bytes.TrimSpace(out), &info); err != nil {
		return fmt.Errorf("upgrade.remote_version_decode(%s): %w", rn.Name, err)
	}
	if expectedCommit != "" && expectedCommit != unknownBuild && info.Commit != expectedCommit {
		return fmt.Errorf("upgrade.remote_version_mismatch(%s): got commit %q, expected %q", rn.Name, info.Commit, expectedCommit)
	}
	_, err = fmt.Fprintf(deps.out, "[remote:%s] Verified version=%s commit=%s\n", rn.Name, info.Version, info.Commit)
	return err
}

func verifyRemoteServiceActive(ctx context.Context, rn remoteNodeConfig, deps upgradeDeps) error {
	statusCmd, err := remoteStatusCommand(rn.Manager, rn.Service)
	if err != nil {
		return fmt.Errorf("upgrade.remote_status_cmd(%s): %w", rn.Name, err)
	}
	if _, err := deps.runner.Run(ctx, cmdRequest{
		Name: "ssh",
		Args: []string{rn.SSH, statusCmd},
	}); err != nil {
		return fmt.Errorf("upgrade.remote_service_active(%s): %w", rn.Name, err)
	}
	_, err = fmt.Fprintf(deps.out, "[remote:%s] Service %s is active\n", rn.Name, rn.Service)
	return err
}

func waitForNodeOnlineAPI(ctx context.Context, hubURL, token, nodeID string, deps upgradeDeps) error {
	endpoint := strings.TrimRight(hubURL, "/") + "/api/v1/nodes"
	deadline := deps.now().Add(deps.nodeTimeout)
	var lastErr error
	for {
		online, err := probeNodeOnlineOnce(ctx, endpoint, token, nodeID, deps.httpClient)
		if err == nil && online {
			return nil
		}
		lastErr = err
		if !deps.now().Before(deadline) {
			return fmt.Errorf("node %q did not become online within %s: %w", nodeID, deps.nodeTimeout, lastErr)
		}
		if sleepErr := deps.sleep(ctx, deps.nodeOnlinePoll); sleepErr != nil {
			return sleepErr
		}
	}
}

func probeNodeOnlineOnce(ctx context.Context, endpoint, token, nodeID string, client *http.Client) (online bool, retErr error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() {
		if closeErr := drainAndClose(resp.Body, maxNodesAPIBodyBytes); closeErr != nil && retErr == nil {
			retErr = closeErr
		}
	}()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("GET %s returned status %d", endpoint, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxNodesAPIBodyBytes))
	if err != nil {
		return false, err
	}
	var nodes []openapi.NodeDTO
	if err := json.Unmarshal(body, &nodes); err != nil {
		return false, fmt.Errorf("decode nodes response: %w", err)
	}
	for _, n := range nodes {
		if n.Id == nodeID || n.Name == nodeID {
			if n.State == string(domain.NodeStateOnline) {
				return true, nil
			}
			return false, fmt.Errorf("node %q state is %q", nodeID, n.State)
		}
	}
	return false, fmt.Errorf("node %q not found in Hub node list (%d nodes)", nodeID, len(nodes))
}

// shellQuote wraps s in POSIX single quotes, escaping embedded single quotes safely.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

// shellQuoteRemotePath safely quotes a remote POSIX path while allowing a leading "$HOME/" prefix to expand.
func shellQuoteRemotePath(p string) string {
	if rest, ok := strings.CutPrefix(p, "$HOME/"); ok {
		return `"$HOME/"` + shellQuote(rest)
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return `"$HOME/"` + shellQuote(rest)
	}
	return shellQuote(p)
}

func expandTildePath(p string, userHomeDir func() (string, error)) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := userHomeDir()
		if err != nil {
			return "", err
		}
		if p == "~" {
			return home, nil
		}
		return filepath.Join(home, strings.TrimPrefix(p, "~/")), nil
	}
	return p, nil
}

func deriveHubURLFromHealthz(healthzURL string) string {
	trimmed := strings.TrimSpace(healthzURL)
	if base, ok := strings.CutSuffix(trimmed, "/healthz"); ok {
		return base
	}
	return ""
}

func drainAndClose(rc io.ReadCloser, limit int64) error {
	_, drainErr := io.Copy(io.Discard, io.LimitReader(rc, limit))
	closeErr := rc.Close()
	return errors.Join(drainErr, closeErr)
}

func writeUpgradeWarning(w io.Writer, format string, args ...any) {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		return
	}
}

// scpRemotePath converts "$HOME/..." or "~/..." into a relative path so OpenSSH scp
// resolves it relative to the remote user's home directory without shell expansion quirks.
func scpRemotePath(p string) string {
	if rest, ok := strings.CutPrefix(p, "$HOME/"); ok {
		return rest
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return rest
	}
	return p
}
