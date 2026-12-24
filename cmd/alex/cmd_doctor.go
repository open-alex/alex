package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/version"
)

type doctorCheck struct {
	Name    string `json:"name"`
	Status  string `json:"status"` // "ok", "warn", "fail"
	Detail  string `json:"detail"`
	FixHint string `json:"fix_hint,omitempty"`
}

type doctorCLI struct {
	Name    string `json:"name"`
	Harness string `json:"harness"`
	Path    string `json:"path,omitempty"`
	Found   bool   `json:"found"`
}

type doctorReport struct {
	OK              bool          `json:"ok"`
	Version         version.Info  `json:"version"`
	Home            string        `json:"home"`
	HubURL          string        `json:"hub_url"`
	HubReachable    bool          `json:"hub_reachable"`
	HubProtocol     int           `json:"hub_protocol_version,omitempty"`
	ProtocolMatched bool          `json:"protocol_matched"`
	InstalledCLIs   []doctorCLI   `json:"installed_clis"`
	Checks          []doctorCheck `json:"checks"`
}

type doctorDeps struct {
	findBinary func(string) string
	httpClient *http.Client
	udsPathFn  func(string) (string, error)
}

func runDoctorCmd(ctx context.Context, cfg appConfig, args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	hubURLFlag := fs.String("hub-url", cfg.HubURL, "Hub base URL to probe")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg.HubURL = strings.TrimRight(strings.TrimSpace(*hubURLFlag), "/")
	rep := runDoctorChecks(ctx, cfg, doctorDeps{
		findBinary: findBinaryCommon,
		httpClient: &http.Client{Timeout: 3 * time.Second},
		udsPathFn:  node.ShortSocketPath,
	})
	if cfg.JSONOut {
		printJSON(rep)
	} else {
		fmt.Printf("Alex Doctor (v%s, protocol=%d)\n", rep.Version.Label(), rep.Version.ProtocolVersion)
		fmt.Printf("  Home: %s\n  Hub:  %s\n", rep.Home, rep.HubURL)
		for _, c := range rep.Checks {
			tag := "[OK]  "
			switch c.Status {
			case "warn":
				tag = "[WARN]"
			case "fail":
				tag = "[FAIL]"
			}
			fmt.Printf("  %s %-18s %s\n", tag, c.Name, c.Detail)
			if c.FixHint != "" {
				fmt.Printf("         hint: %s\n", c.FixHint)
			}
		}
		if rep.OK {
			fmt.Println("Result: healthy")
		} else {
			fmt.Println("Result: checks failed")
		}
	}
	if !rep.OK {
		return errSilentExit
	}
	return nil
}

func runDoctorChecks(ctx context.Context, cfg appConfig, deps doctorDeps) doctorReport {
	if deps.findBinary == nil {
		deps.findBinary = findBinaryCommon
	}
	if deps.httpClient == nil {
		deps.httpClient = &http.Client{Timeout: 3 * time.Second}
	}
	if deps.udsPathFn == nil {
		deps.udsPathFn = node.ShortSocketPath
	}

	rep := doctorReport{
		OK:      true,
		Version: version.Current(),
		Home:    cfg.Home,
		HubURL:  cfg.HubURL,
	}

	add := func(c doctorCheck) {
		if c.Status == "fail" {
			rep.OK = false
		}
		rep.Checks = append(rep.Checks, c)
	}

	// 1. Config home directory
	if info, err := os.Stat(cfg.Home); err != nil {
		if os.IsNotExist(err) {
			add(doctorCheck{
				Name:    "config_home",
				Status:  "warn",
				Detail:  fmt.Sprintf("%s does not exist yet", cfg.Home),
				FixHint: "run `alex hub init` on the Hub host or `alex node up` on a Node",
			})
		} else {
			add(doctorCheck{
				Name:   "config_home",
				Status: "fail",
				Detail: err.Error(),
			})
		}
	} else if !info.IsDir() {
		add(doctorCheck{
			Name:   "config_home",
			Status: "fail",
			Detail: fmt.Sprintf("%s is not a directory", cfg.Home),
		})
	} else {
		add(doctorCheck{
			Name:   "config_home",
			Status: "ok",
			Detail: cfg.Home,
		})
	}

	// 2. Hub DB & recovery key (warnings only, since Node-only hosts don't hold Hub DB).
	if info, err := os.Stat(cfg.dbPath()); err == nil && !info.IsDir() {
		add(doctorCheck{
			Name:   "hub_db",
			Status: "ok",
			Detail: fmt.Sprintf("%s (%d bytes)", cfg.dbPath(), info.Size()),
		})
	} else {
		add(doctorCheck{
			Name:    "hub_db",
			Status:  "warn",
			Detail:  fmt.Sprintf("not present at %s (expected on Node-only hosts)", cfg.dbPath()),
			FixHint: "run `alex hub init` if this host runs the Hub",
		})
	}

	closed := 0
	if st, err := store.OpenReadOnly(ctx, cfg.dbPath()); err == nil {
		closed, _ = unopened(ctx, st, cfg.recoveryKeyPath())
		_ = st.Close()
	}
	if info, err := os.Stat(cfg.recoveryKeyPath()); closed > 0 {
		add(doctorCheck{
			Name:    "recovery_key",
			Status:  "fail",
			Detail:  fmt.Sprintf("%d saved secrets cannot be opened with %s", closed, cfg.recoveryKeyPath()),
			FixHint: "put the original recovery.key there. `alex hub init --new-key` makes another one, after which every secret has to be entered again",
		})
	} else if err == nil && !info.IsDir() {
		perm := info.Mode().Perm()
		if perm&0o077 != 0 {
			add(doctorCheck{
				Name:    "recovery_key",
				Status:  "warn",
				Detail:  fmt.Sprintf("%s permissions are %#o (recommend 0600)", cfg.recoveryKeyPath(), perm),
				FixHint: fmt.Sprintf("chmod 600 %s", cfg.recoveryKeyPath()),
			})
		} else {
			add(doctorCheck{
				Name:   "recovery_key",
				Status: "ok",
				Detail: fmt.Sprintf("%s (%#o)", cfg.recoveryKeyPath(), perm),
			})
		}
	} else {
		add(doctorCheck{
			Name:    "recovery_key",
			Status:  "warn",
			Detail:  fmt.Sprintf("not present at %s (expected on Node-only hosts)", cfg.recoveryKeyPath()),
			FixHint: "run `alex hub init` if this host runs the Hub",
		})
	}

	// 3. Git availability (required for safe worktree probing).
	if gitPath := deps.findBinary("git"); gitPath != "" {
		add(doctorCheck{
			Name:   "git",
			Status: "ok",
			Detail: gitPath,
		})
	} else {
		add(doctorCheck{
			Name:    "git",
			Status:  "fail",
			Detail:  "git binary not found in PATH or common locations",
			FixHint: "install git to enable worktree isolation",
		})
	}

	// 4. Short-path UDS socket directory readiness (macOS < 104-byte limit).
	if sockPath, err := deps.udsPathFn("doctor-check"); err != nil {
		add(doctorCheck{
			Name:   "uds_dir",
			Status: "fail",
			Detail: err.Error(),
		})
	} else if len(sockPath) >= 104 {
		add(doctorCheck{
			Name:   "uds_dir",
			Status: "fail",
			Detail: fmt.Sprintf("UDS path %q exceeds 104-byte limit (%d)", sockPath, len(sockPath)),
		})
	} else {
		add(doctorCheck{
			Name:   "uds_dir",
			Status: "ok",
			Detail: fmt.Sprintf("%s (%d bytes)", sockPath, len(sockPath)),
		})
	}

	// 5. Installed CLI harnesses via findBinaryCommon.
	specs := []struct {
		bin     string
		harness domain.HarnessKind
	}{
		{bin: "codex", harness: domain.HarnessCodex},
		{bin: "claude", harness: domain.HarnessCC},
		{bin: "agy", harness: domain.HarnessAgy},
	}
	var foundSummary []string
	for _, sp := range specs {
		p := deps.findBinary(sp.bin)
		rep.InstalledCLIs = append(rep.InstalledCLIs, doctorCLI{
			Name:    sp.bin,
			Harness: string(sp.harness),
			Path:    p,
			Found:   p != "",
		})
		if p != "" {
			foundSummary = append(foundSummary, fmt.Sprintf("%s=%s", sp.bin, p))
		}
	}
	if len(foundSummary) > 0 {
		add(doctorCheck{
			Name:   "clis",
			Status: "ok",
			Detail: strings.Join(foundSummary, ", "),
		})
	} else {
		add(doctorCheck{
			Name:    "clis",
			Status:  "warn",
			Detail:  "no supported CLI harnesses detected (codex, claude, agy)",
			FixHint: "install codex, claude, or agy into PATH, ~/.local/bin, /opt/homebrew/bin, or /usr/local/bin",
		})
	}

	// 6. Hub reachability & protocol version check.
	statusURL := strings.TrimRight(cfg.HubURL, "/") + "/api/v1/status"
	req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, nil)
	if reqErr != nil {
		add(doctorCheck{
			Name:   "hub_reachability",
			Status: "fail",
			Detail: reqErr.Error(),
		})
		add(doctorCheck{
			Name:   "protocol_version",
			Status: "warn",
			Detail: "skipped (Hub unreachable)",
		})
		return rep
	}
	resp, doErr := deps.httpClient.Do(req)
	if doErr != nil {
		add(doctorCheck{
			Name:    "hub_reachability",
			Status:  "fail",
			Detail:  fmt.Sprintf("%s unreachable: %v", statusURL, doErr),
			FixHint: "start the Hub with `alex hub serve` or pass --hub-url / ALEX_HUB",
		})
		add(doctorCheck{
			Name:   "protocol_version",
			Status: "warn",
			Detail: "skipped (Hub unreachable)",
		})
		return rep
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode >= 300 {
		add(doctorCheck{
			Name:    "hub_reachability",
			Status:  "fail",
			Detail:  fmt.Sprintf("%s returned HTTP %d", statusURL, resp.StatusCode),
			FixHint: "check Hub logs and ensure /api/v1/status is healthy",
		})
		add(doctorCheck{
			Name:   "protocol_version",
			Status: "warn",
			Detail: "skipped (Hub returned error status)",
		})
		return rep
	}
	rep.HubReachable = true
	add(doctorCheck{
		Name:   "hub_reachability",
		Status: "ok",
		Detail: fmt.Sprintf("%s (HTTP %d)", statusURL, resp.StatusCode),
	})

	var st struct {
		Version version.Info `json:"version"`
	}
	if err := json.Unmarshal(body, &st); err != nil {
		add(doctorCheck{
			Name:   "protocol_version",
			Status: "fail",
			Detail: fmt.Sprintf("invalid status JSON: %v", err),
		})
		return rep
	}
	rep.HubProtocol = st.Version.ProtocolVersion
	if st.Version.ProtocolVersion == version.ProtocolVersion {
		rep.ProtocolMatched = true
		add(doctorCheck{
			Name:   "protocol_version",
			Status: "ok",
			Detail: fmt.Sprintf("cli=%d hub=%d (hub_version=%s)", version.ProtocolVersion, st.Version.ProtocolVersion, st.Version.Label()),
		})
	} else {
		add(doctorCheck{
			Name:    "protocol_version",
			Status:  "fail",
			Detail:  fmt.Sprintf("mismatch: cli=%d hub=%d (hub_version=%s)", version.ProtocolVersion, st.Version.ProtocolVersion, st.Version.Label()),
			FixHint: "upgrade alex on the older host so Hub and CLI share the same protocol_version",
		})
	}
	return rep
}
