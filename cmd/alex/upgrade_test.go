package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeDirEntry struct {
	name  string
	isDir bool
}

func (f fakeDirEntry) Name() string               { return f.name }
func (f fakeDirEntry) IsDir() bool                { return f.isDir }
func (f fakeDirEntry) Type() fs.FileMode          { return 0 }
func (f fakeDirEntry) Info() (fs.FileInfo, error) { return nil, nil }

type recordingRunner struct {
	mu      sync.Mutex
	calls   []cmdRequest
	handler func(ctx context.Context, req cmdRequest) ([]byte, error)
}

func (r *recordingRunner) Run(ctx context.Context, req cmdRequest) ([]byte, error) {
	r.mu.Lock()
	r.calls = append(r.calls, req)
	r.mu.Unlock()
	if r.handler != nil {
		return r.handler(ctx, req)
	}
	return nil, nil
}

func (r *recordingRunner) snapshot() []cmdRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

func TestParseRemoteNodeSpec(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		spec    string
		want    remoteNodeConfig
		wantErr string
	}{
		{
			name: "linux default manager and bin",
			spec: "ssh=ops@node1.example.com,platform=linux/amd64,service=alex-node.service",
			want: remoteNodeConfig{
				Name:     "ops@node1.example.com",
				SSH:      "ops@node1.example.com",
				Platform: "linux/amd64",
				Bin:      defaultRemoteBinPath,
				Service:  "alex-node.service",
				Manager:  serviceManagerSystemdUser,
			},
		},
		{
			name: "darwin with explicit fields",
			spec: "name=mac-worker,ssh=ops@node2.example.com,platform=darwin/arm64,bin=/opt/alex/bin/alex,service=io.example.alex-node,node=mac-worker,codesign=Alex Local Codesign",
			want: remoteNodeConfig{
				Name:             "mac-worker",
				SSH:              "ops@node2.example.com",
				Platform:         "darwin/arm64",
				Bin:              "/opt/alex/bin/alex",
				Service:          "io.example.alex-node",
				Manager:          serviceManagerLaunchd,
				NodeID:           "mac-worker",
				CodesignIdentity: "Alex Local Codesign",
			},
		},
		{
			name:    "missing ssh",
			spec:    "platform=linux/amd64,service=alex-node.service",
			wantErr: "ssh target is required",
		},
		{
			name:    "invalid platform",
			spec:    "ssh=ops@node1.example.com,platform=windows/amd64,service=alex-node.service",
			wantErr: "unsupported target OS",
		},
		{
			name:    "missing service",
			spec:    "ssh=ops@node1.example.com,platform=linux/amd64",
			wantErr: "service name is required",
		},
		{
			name:    "unknown key",
			spec:    "ssh=ops@node1.example.com,platform=linux/amd64,service=alex-node.service,foo=bar",
			wantErr: "unknown key",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseRemoteNodeSpec(tc.spec)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("parseRemoteNodeSpec(%q) error = %v, want substring %q", tc.spec, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseRemoteNodeSpec(%q) unexpected error: %v", tc.spec, err)
			}
			if got != tc.want {
				t.Fatalf("parseRemoteNodeSpec(%q) = %+v, want %+v", tc.spec, got, tc.want)
			}
		})
	}
}

func TestResolveUpgradeOptionsPrecedence(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "deploy.toml")
	cfgContent := `
bin = "~/custom/bin/alex"
codesign_identity = "From File"
services = ["com.example.alex-hub"]
healthz_url = "http://127.0.0.1:19740/healthz"
healthz_timeout = "12s"
hub_token = "file-token"

[[remotes]]
name = "linux-1"
ssh = "ops@node1.example.com"
platform = "linux/amd64"
service = "alex-node.service"
`
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	homeDir := filepath.Join(tmpDir, "home")
	cmd := newUpgradeCmd(&tmpDir)
	if err := cmd.Flags().Set("codesign-identity", "From CLI"); err != nil {
		t.Fatalf("set flag: %v", err)
	}

	cliOpts := upgradeOptions{
		configPath:       cfgPath,
		repoDir:          tmpDir,
		codesignIdentity: "From CLI",
		healthzURL:       defaultHealthzURL,
		healthzTimeout:   defaultHealthzTimeout,
	}
	envMap := map[string]string{
		envCodesignIdentity: "From Env",
		envHubToken:         "env-token",
	}

	got, err := resolveUpgradeOptions(
		cmd,
		cliOpts,
		[]string{"ssh=ops@node2.example.com,platform=darwin/arm64,service=io.example.alex-node"},
		func(k string) string { return envMap[k] },
		func() (string, error) { return homeDir, nil },
	)
	if err != nil {
		t.Fatalf("resolveUpgradeOptions: %v", err)
	}

	if got.binPath != filepath.Join(homeDir, "custom/bin/alex") {
		t.Fatalf("binPath = %q, want %q", got.binPath, filepath.Join(homeDir, "custom/bin/alex"))
	}
	if got.codesignIdentity != "From CLI" {
		t.Fatalf("codesignIdentity = %q, want %q (CLI flag overrides env & file)", got.codesignIdentity, "From CLI")
	}
	if got.hubToken != "env-token" {
		t.Fatalf("hubToken = %q, want %q (env overrides file)", got.hubToken, "env-token")
	}
	if got.healthzURL != "http://127.0.0.1:19740/healthz" || got.healthzTimeout != 12*time.Second {
		t.Fatalf("healthz = (%q, %s), want (http://127.0.0.1:19740/healthz, 12s)", got.healthzURL, got.healthzTimeout)
	}
	if got.hubURL != "http://127.0.0.1:19740" {
		t.Fatalf("hubURL = %q, want derived http://127.0.0.1:19740", got.hubURL)
	}
	if len(got.remotes) != 2 {
		t.Fatalf("len(remotes) = %d, want 2", len(got.remotes))
	}
}

func TestDetectLocalServicesAndHubFirstOrdering(t *testing.T) {
	t.Parallel()

	t.Run("darwin launchd", func(t *testing.T) {
		t.Parallel()
		deps := upgradeDeps{
			goos:        "darwin",
			userHomeDir: func() (string, error) { return "/Users/example", nil },
			readDir: func(string) ([]os.DirEntry, error) {
				return []os.DirEntry{
					fakeDirEntry{name: "com.other.agent.plist"},
					fakeDirEntry{name: "io.example.alex-node.plist"},
					fakeDirEntry{name: "io.example.alex-hub.plist"},
					fakeDirEntry{name: "notes.txt"},
				}, nil
			},
		}
		got, err := detectLocalServices(context.Background(), deps)
		if err != nil {
			t.Fatalf("detectLocalServices darwin: %v", err)
		}
		want := []string{"io.example.alex-hub", "io.example.alex-node"}
		if !slices.Equal(got, want) {
			t.Fatalf("darwin services = %v, want %v", got, want)
		}
	})

	t.Run("linux systemd user", func(t *testing.T) {
		t.Parallel()
		runner := &recordingRunner{
			handler: func(context.Context, cmdRequest) ([]byte, error) {
				return []byte("alex-node.service enabled enabled\nother.service disabled disabled\nalex-hub.service enabled enabled\n"), nil
			},
		}
		deps := upgradeDeps{
			goos:   "linux",
			runner: runner,
		}
		got, err := detectLocalServices(context.Background(), deps)
		if err != nil {
			t.Fatalf("detectLocalServices linux: %v", err)
		}
		want := []string{"alex-hub.service", "alex-node.service"}
		if !slices.Equal(got, want) {
			t.Fatalf("linux services = %v, want %v", got, want)
		}
	})
}

func TestRunUpgradeLocalAtomicBuildSignRestartAndHealthz(t *testing.T) {
	t.Parallel()

	var healthzAttempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		if healthzAttempts.Add(1) < 2 {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","hub_id":"default"}`))
	}))
	t.Cleanup(srv.Close)

	tmpDir := t.TempDir()
	binPath := filepath.Join(tmpDir, "bin", "alex")

	var signedTmpPath string
	runner := &recordingRunner{
		handler: func(_ context.Context, req cmdRequest) ([]byte, error) {
			switch req.Name {
			case "git":
				if slices.Contains(req.Args, "rev-parse") {
					return []byte("abc123def456\n"), nil
				}
				return nil, errors.New("no tag")
			case "go":
				// Simulate `go build -o <tmpPath> ./cmd/alex` writing a binary.
				idx := slices.Index(req.Args, "-o")
				if idx < 0 || idx+1 >= len(req.Args) {
					return nil, errors.New("missing -o")
				}
				if err := os.WriteFile(req.Args[idx+1], []byte("#!/bin/sh\necho fake-alex\n"), 0o600); err != nil {
					return nil, err
				}
				return nil, nil
			case "codesign":
				signedTmpPath = req.Args[len(req.Args)-1]
				return nil, nil
			default:
				return nil, nil
			}
		},
	}

	var out bytes.Buffer
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	deps := upgradeDeps{
		runner:      runner,
		httpClient:  srv.Client(),
		goos:        "darwin",
		goarch:      "arm64",
		uid:         501,
		userHomeDir: func() (string, error) { return tmpDir, nil },
		readDir: func(string) ([]os.DirEntry, error) {
			return []os.DirEntry{fakeDirEntry{name: "io.example.alex-hub.plist"}}, nil
		},
		now:            func() time.Time { return now },
		sleep:          func(context.Context, time.Duration) error { now = now.Add(500 * time.Millisecond); return nil },
		healthzPoll:    500 * time.Millisecond,
		nodeOnlinePoll: 500 * time.Millisecond,
		nodeTimeout:    5 * time.Second,
		out:            &out,
	}

	opts := upgradeOptions{
		repoDir:          tmpDir,
		binPath:          binPath,
		codesignIdentity: "Alex Local Codesign",
		healthzURL:       srv.URL + "/healthz",
		healthzTimeout:   10 * time.Second,
	}

	if err := runUpgrade(context.Background(), opts, deps); err != nil {
		t.Fatalf("runUpgrade: %v\noutput:\n%s", err, out.String())
	}

	// Verify atomic installation and executable permissions.
	info, err := os.Stat(binPath)
	if err != nil {
		t.Fatalf("stat installed binary: %v", err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("installed binary mode = %o, want executable", info.Mode().Perm())
	}

	// Verify codesign ran on sibling temp file BEFORE atomic rename.
	if signedTmpPath == "" || signedTmpPath == binPath || filepath.Dir(signedTmpPath) != filepath.Dir(binPath) {
		t.Fatalf("codesign target = %q, want sibling temp file in %q", signedTmpPath, filepath.Dir(binPath))
	}

	// Verify call sequence included pnpm build, go build, codesign, launchctl kickstart.
	calls := runner.snapshot()
	var seenPnpm, seenGoBuild, seenCodesign, seenLaunchctl bool
	for _, c := range calls {
		switch c.Name {
		case "pnpm":
			seenPnpm = true
		case "go":
			seenGoBuild = true
			if !strings.Contains(strings.Join(c.Args, " "), "main.commit=abc123def456") {
				t.Fatalf("go build missing commit ldflag: %v", c.Args)
			}
		case "codesign":
			seenCodesign = true
			if !slices.Equal(c.Args[:5], []string{"--force", "--sign", "Alex Local Codesign", "--identifier", darwinCodesignIdentifier}) {
				t.Fatalf("codesign args = %v", c.Args)
			}
		case "launchctl":
			seenLaunchctl = true
			if !slices.Equal(c.Args, []string{"kickstart", "-k", "gui/501/io.example.alex-hub"}) {
				t.Fatalf("launchctl args = %v", c.Args)
			}
		}
	}
	if !seenPnpm || !seenGoBuild || !seenCodesign || !seenLaunchctl {
		t.Fatalf("missing expected commands: pnpm=%t go=%t codesign=%t launchctl=%t",
			seenPnpm, seenGoBuild, seenCodesign, seenLaunchctl)
	}
	if healthzAttempts.Load() != 2 {
		t.Fatalf("healthz attempts = %d, want 2", healthzAttempts.Load())
	}
}

func TestRunUpgradeRemoteRollingDedupCrossBuildAndVerify(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/nodes" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"linux-1","name":"linux-1","state":"online"},{"id":"linux-2","name":"linux-2","state":"online"}]`))
	}))
	t.Cleanup(srv.Close)

	var crossBuildCount atomic.Int32
	runner := &recordingRunner{
		handler: func(_ context.Context, req cmdRequest) ([]byte, error) {
			switch req.Name {
			case "git":
				if slices.Contains(req.Args, "rev-parse") {
					return []byte("deadbeef1234\n"), nil
				}
				return nil, errors.New("no tag")
			case "go":
				crossBuildCount.Add(1)
				if !slices.Contains(req.Env, "GOOS=linux") || !slices.Contains(req.Env, "GOARCH=amd64") || !slices.Contains(req.Env, "CGO_ENABLED=0") {
					return nil, errors.New("unexpected cross-build env: " + strings.Join(req.Env, ","))
				}
				idx := slices.Index(req.Args, "-o")
				if err := os.WriteFile(req.Args[idx+1], []byte("elf-binary"), 0o600); err != nil {
					return nil, err
				}
				return nil, nil
			case "ssh":
				if len(req.Args) >= 2 && strings.Contains(req.Args[1], "version --json") {
					return []byte(`{"version":"dev","commit":"deadbeef1234","build_date":"2026-12-11T10:00:00Z","go_version":"go1.27"}`), nil
				}
				return []byte("active\n"), nil
			default:
				return nil, nil
			}
		},
	}

	var out bytes.Buffer
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	deps := upgradeDeps{
		runner:         runner,
		httpClient:     srv.Client(),
		goos:           "darwin",
		goarch:         "arm64",
		now:            func() time.Time { return now },
		sleep:          func(context.Context, time.Duration) error { now = now.Add(time.Second); return nil },
		nodeOnlinePoll: time.Second,
		nodeTimeout:    10 * time.Second,
		out:            &out,
	}

	opts := upgradeOptions{
		repoDir:   t.TempDir(),
		skipWeb:   true,
		skipLocal: true,
		hubURL:    srv.URL,
		hubToken:  "test-token",
		remotes: []remoteNodeConfig{
			{
				Name:     "linux-1",
				SSH:      "ops@node1.example.com",
				Platform: "linux/amd64",
				Bin:      "$HOME/.local/bin/alex",
				Service:  "alex-node.service",
				Manager:  serviceManagerSystemdUser,
				NodeID:   "linux-1",
			},
			{
				Name:     "linux-2",
				SSH:      "ops@node2.example.com",
				Platform: "linux/amd64",
				Bin:      "/opt/alex/alex",
				Service:  "alex-node.service",
				Manager:  serviceManagerSystemd,
				NodeID:   "linux-2",
			},
		},
	}

	if err := runUpgrade(context.Background(), opts, deps); err != nil {
		t.Fatalf("runUpgrade remote: %v\noutput:\n%s", err, out.String())
	}
	if crossBuildCount.Load() != 1 {
		t.Fatalf("crossBuildCount = %d, want 1 (same platform deduplicated)", crossBuildCount.Load())
	}

	calls := runner.snapshot()
	var scpCalls int
	for _, c := range calls {
		if c.Name == "scp" {
			scpCalls++
			if strings.Contains(c.Args[1], "$HOME/") {
				t.Fatalf("scp destination should normalize $HOME/ prefix: %v", c.Args)
			}
		}
	}
	if scpCalls != 2 {
		t.Fatalf("scpCalls = %d, want 2", scpCalls)
	}
}

func TestRunUpgradeDryRunDoesNotMutate(t *testing.T) {
	t.Parallel()

	runner := &recordingRunner{
		handler: func(_ context.Context, req cmdRequest) ([]byte, error) {
			if req.Name == "git" && slices.Contains(req.Args, "rev-parse") {
				return []byte("cafebabe0001\n"), nil
			}
			return nil, nil
		},
	}

	var out bytes.Buffer
	tmpDir := t.TempDir()
	binPath := filepath.Join(tmpDir, "alex")
	deps := upgradeDeps{
		runner:      runner,
		goos:        "darwin",
		goarch:      "arm64",
		uid:         501,
		userHomeDir: func() (string, error) { return tmpDir, nil },
		readDir: func(string) ([]os.DirEntry, error) {
			return []os.DirEntry{fakeDirEntry{name: "io.example.alex-hub.plist"}}, nil
		},
		now:   func() time.Time { return time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC) },
		sleep: func(context.Context, time.Duration) error { return nil },
		out:   &out,
	}

	opts := upgradeOptions{
		repoDir:          tmpDir,
		binPath:          binPath,
		codesignIdentity: "Alex Local Codesign",
		dryRun:           true,
		healthzURL:       defaultHealthzURL,
		healthzTimeout:   defaultHealthzTimeout,
		remotes: []remoteNodeConfig{
			{
				Name:     "node-1",
				SSH:      "ops@node1.example.com",
				Platform: "linux/amd64",
				Bin:      "$HOME/.local/bin/alex",
				Service:  "alex-node.service",
				Manager:  serviceManagerSystemdUser,
			},
		},
	}

	if err := runUpgrade(context.Background(), opts, deps); err != nil {
		t.Fatalf("dry-run runUpgrade: %v", err)
	}
	if _, err := os.Stat(binPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run should not create %s", binPath)
	}
	for _, c := range runner.snapshot() {
		if c.Name != "git" {
			t.Fatalf("dry-run executed mutating command %q %v", c.Name, c.Args)
		}
	}
}

func TestShellQuotingSafety(t *testing.T) {
	t.Parallel()

	got := shellQuote("alex'node;rm -rf /")
	want := "'alex'\"'\"'node;rm -rf /'"
	if got != want {
		t.Fatalf("shellQuote = %q, want %q", got, want)
	}
	if p := shellQuoteRemotePath("$HOME/.local/bin/alex"); p != `"$HOME/"'.local/bin/alex'` {
		t.Fatalf("shellQuoteRemotePath($HOME) = %q", p)
	}
	if p := shellQuoteRemotePath("/opt/my'dir/alex"); p != "'/opt/my'\"'\"'dir/alex'" {
		t.Fatalf("shellQuoteRemotePath(abs) = %q", p)
	}
}

func TestWaitForHealthzTimeout(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	var out bytes.Buffer
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	deps := upgradeDeps{
		httpClient:  srv.Client(),
		now:         func() time.Time { return now },
		sleep:       func(context.Context, time.Duration) error { now = now.Add(time.Second); return nil },
		healthzPoll: time.Second,
		out:         &out,
	}

	err := waitForHealthz(context.Background(), srv.URL, 2*time.Second, deps)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("waitForHealthz error = %v, want timeout", err)
	}
}

func TestUpgradeLocalOnly(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cfg := filepath.Join(home, "deploy.toml")
	if err := os.WriteFile(cfg, []byte(`services=["example.alex-hub"]
codesign_identity="Local Signing"
[[remotes]]
name="ignored"
ssh="example.invalid"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		flags    []string
		conflict bool
	}{
		{"ignore configured remote", nil, false},
		{"reject skip local", []string{"--skip-local"}, true},
		{"reject remote", []string{"--remote", "ssh=example.invalid"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmd := newUpgradeCmd(&home)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(append([]string{"--config", cfg, "--local-only", "--dry-run", "--repo", home}, tc.flags...))
			err := cmd.ExecuteContext(t.Context())
			if tc.conflict {
				if err == nil || !strings.Contains(out.String(), "--local-only cannot be combined") {
					t.Fatalf("unexpected flag handling: %v %s", err, out.String())
				}
				return
			}
			if err != nil || strings.Contains(out.String(), "[remote") || !strings.Contains(out.String(), "example.alex-hub") {
				t.Fatalf("unexpected plan: %v %s", err, out.String())
			}
		})
	}
}
