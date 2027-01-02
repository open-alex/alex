package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/extension"
	"github.com/open-alex/alex/internal/version"
)

var errSilentExit = errors.New("exit non-zero")

type appConfig struct {
	Home    string
	HubURL  string
	JSONOut bool
}

func defaultConfig() appConfig {
	home := os.Getenv("ALEX_HOME")
	if home == "" {
		uHome, err := os.UserHomeDir()
		if err != nil {
			uHome = "."
		}
		home = filepath.Join(uHome, ".alex")
	}
	hubURL := os.Getenv("ALEX_HUB")
	if hubURL == "" {
		hubURL = "http://127.0.0.1:9740"
	}
	return appConfig{Home: home, HubURL: strings.TrimRight(hubURL, "/")}
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "extension-worker" {
		if extension.Worker(os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		return
	}
	cfg := defaultConfig()
	args := os.Args[1:]
	var filtered []string
	for _, a := range args {
		if a == "--json" {
			cfg.JSONOut = true
			continue
		}
		filtered = append(filtered, a)
	}
	if len(filtered) == 0 {
		printUsage()
		os.Exit(1)
	}

	ctx := context.Background()
	var err error
	switch filtered[0] {
	case "stage-supervisor":
		err = runStageSupervisor(ctx, cfg, filtered[1:])
	case "hub":
		err = runHubCmd(ctx, cfg, filtered[1:])
	case "node":
		err = runNodeCmd(ctx, cfg, filtered[1:])
	case "doctor":
		err = runDoctorCmd(ctx, cfg, filtered[1:])
	case "worktree":
		err = runWorktreeCmd(ctx, cfg, filtered[1:])
	case "kb":
		err = runKBCmd(ctx, cfg, filtered[1:])
	case "chat":
		err = runChatCmd(ctx, cfg, filtered[1:])
	case "thread":
		err = runThreadCmd(ctx, cfg, filtered[1:])
	case "trigger":
		err = runTriggerCmd(ctx, cfg, filtered[1:])
	case "mission":
		err = runMissionCmd(ctx, cfg, filtered[1:])
	case "desk":
		err = runDeskCmd(ctx, cfg, filtered[1:])
	case "approval":
		err = runApprovalCmd(ctx, cfg, filtered[1:])
	case "search":
		err = runSearchCmd(ctx, cfg, filtered[1:])
	case "telemetry":
		err = runTelemetryCmd(ctx, cfg, filtered[1:])
	case "config":
		err = runConfigCmd(ctx, cfg, filtered[1:])
	case "browser":
		err = runBrowserCmd(ctx, filtered[1:])
	case "desktop":
		err = runDesktopCmd(filtered[1:])
	case "mcp-shim":
		err = runMCPShimCmd(ctx, filtered[1:])
	case "eval":
		err = runEvalCmd(ctx, cfg, filtered[1:])
	case "version":
		if cfg.JSONOut {
			printJSON(version.Current())
		} else {
			v := version.Current()
			fmt.Printf("alex %s (protocol=%d, commit=%s)\n", v.Label(), v.ProtocolVersion, v.Commit)
		}
		return
	case "help", "-h", "--help":
		printUsage()
		return
	default:
		printUsage()
		os.Exit(2)
	}
	if err != nil {
		if errors.Is(err, errSilentExit) {
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Printf(`alex — Multi-Node Personal Assistant Control Plane (v%s)

Usage:
  alex [--json] <command> [args]

Commands:
  version                          Show 3-part SemVer and protocol version
  hub init|serve|backup|restore    Initialize, run, backup, or restore Hub DB & AES Vault
  node install|status|uninstall    Keep this device connected in the background (systemd, launchd or its own guard)
  node pair|up|ls                  Pair compute nodes, run Node daemon in this terminal, or list nodes
  node resume <session>            Go on with a session of this device in a terminal
  doctor [--hub-url URL]           Check config, git, UDS dir, CLIs, Hub reachability & protocol
  worktree ls|diff|merge|clean     Inspect, diff, merge, or clean isolated session worktrees
  kb rebuild                       Rebuild derived cache/sag2.db index from hub/knowledge/
  chat send                        Dispatch a prompt (--auto for Intake Router, --tier for tier)
  config get|set                   View or update default node/harness/model/effort
  thread ls|show|steer|interrupt|detach
                                   Inspect, steer, interrupt, or detach sessions
  trigger ls|create|fire|pause|resume|rm
                                   Manage scheduled/event Triggers with coalesce dedup
  mission create|show|revise       Manage append-only Missions & Revisions
  mission progress <mission>       Say how far it is and what comes next
  desk ls|complete|shelve          List what is still open on your page, and close what you name
  approval ls|approve|deny         Review and resolve pending approvals
  search <query>                   Find past messages containing these words
  telemetry                        Show token usage, cost, and prompt-cache reuse rate
  browser install|login|save       Give turns on this device a browser, and sign in to sites in it
  mcp-shim --socket S --session I  Run stateless stdio MCP <-> UDS bridge
  eval run|compare                 Run 20 internal self-checks (not a score of the assistant) or compare reports
`, version.Current().Label())
}

func (c appConfig) dbPath() string          { return filepath.Join(c.Home, "alex.db") }
func (c appConfig) recoveryKeyPath() string { return filepath.Join(c.Home, "recovery.key") }

func httpDoJSON(ctx context.Context, method, url string, body any, out any) error {
	return requestJSON(ctx, method, url, body, out, false)
}

func requestJSON(ctx context.Context, method, url string, body, out any, owner bool) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Alex-Cli", "1") // some things the owner decides on the page alone
	if owner {
		req.Header.Set("Origin", req.URL.Scheme+"://"+req.URL.Host)
		req.Header.Set("X-Alex-Web", "1")
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func printJSON(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}

func parseKVLabels(raw string) map[string]string {
	out := make(map[string]string)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}
