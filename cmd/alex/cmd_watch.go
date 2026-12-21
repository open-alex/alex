package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/open-alex/alex/internal/release"
)

type stageDriver struct {
	root  string
	group string
}

func (s stageDriver) status(ctx context.Context) (string, bool, error) {
	var st struct {
		Version struct {
			Commit string `json:"commit"`
		} `json:"version"`
		Nodes     int                          `json:"nodes_online"`
		Approvals int                          `json:"pending_approvals"`
		Slots     struct{ Active, Queued int } `json:"slot_status"`
	}
	for _, path := range []string{"/healthz", "/api/v1/status"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:18430"+path, nil)
		if err != nil {
			return "", false, err
		}
		client := http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := client.Do(req)
		if err != nil {
			return "", false, err
		}
		if path != "/healthz" {
			err = json.NewDecoder(res.Body).Decode(&st)
		}
		_ = res.Body.Close()
		if err != nil || res.StatusCode != http.StatusOK {
			return "", false, fmt.Errorf("演练站未就绪")
		}
	}
	if st.Nodes < 1 {
		return "", false, fmt.Errorf("演练节点尚未上线")
	}
	return st.Version.Commit, st.Slots.Active == 0 && st.Slots.Queued == 0 && st.Approvals == 0, nil
}
func (s stageDriver) Idle(ctx context.Context) (bool, error) {
	rev, idle, err := s.status(ctx)
	if err != nil || !idle {
		return false, err
	}
	target, err := os.Readlink(filepath.Join(s.root, "current"))
	if err != nil || !strings.HasPrefix(rev, strings.TrimPrefix(target, "releases/")) {
		return false, fmt.Errorf("演练进程和当前版本不一致")
	}
	return true, nil
}
func (s stageDriver) Healthy(ctx context.Context, revision string) error {
	for {
		got, _, err := s.status(ctx)
		if err == nil && strings.HasPrefix(got, revision) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(450 * time.Millisecond):
		}
	}
}

// launchctl bootout only acknowledges the request. A terminating label
// remains visible for several seconds, during which bootstrap must wait.
func awaitServiceChange(ctx context.Context, up bool, loaded func(context.Context) (bool, error), apply func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	current, err := loaded(ctx)
	if err != nil || current == up {
		return err
	}
	if err = apply(ctx); err != nil {
		return err
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		current, err = loaded(ctx)
		if err != nil || current == up {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
func (s stageDriver) changeService(ctx context.Context, suffix string, up bool) error {
	label := "io.github.open-alex.staging" + suffix
	loaded := func(ctx context.Context) (bool, error) {
		_, err := exec.CommandContext(ctx, "/bin/launchctl", "print", s.group+"/"+label).Output()
		if err == nil {
			return true, nil
		}
		var e *exec.ExitError
		if errors.As(err, &e) && (e.ExitCode() == 113 || strings.Contains(string(e.Stderr), "Could not find service")) {
			return false, nil
		}
		return false, fmt.Errorf("无法确认 %s 的注册状态: %w", label, err)
	}
	args := []string{"bootout", s.group + "/" + label}
	if up {
		args = []string{"bootstrap", s.group, filepath.Join(filepath.Dir(s.root), "Library", "LaunchAgents", label+".plist")}
	}
	return awaitServiceChange(ctx, up, loaded, func(ctx context.Context) error {
		if err := exec.CommandContext(ctx, "/bin/launchctl", args...).Run(); err != nil {
			return fmt.Errorf("launchctl %s %s: %w", args[0], label, err)
		}
		return nil
	})
}
func (s stageDriver) Start(ctx context.Context) error {
	if err := s.changeService(ctx, "", true); err != nil {
		return err
	}
	return s.changeService(ctx, "-node", true)
}
func (s stageDriver) Stop(ctx context.Context) error {
	if err := s.changeService(ctx, "-node", false); err != nil {
		return err
	}
	return s.changeService(ctx, "", false)
}

// Only the separately installed staging services are eligible. In particular
// there is no command-line flag for a production home, URL or service name.
func runStageSupervisor(ctx context.Context, cfg appConfig, args []string) error {
	home, err := os.UserHomeDir()
	root := filepath.Join(home, ".alex-staging")
	if err != nil || runtime.GOOS != "darwin" || cfg.Home != filepath.Join(root, "home") || len(args) != 0 {
		return fmt.Errorf("仅允许独立的 macOS 演练站看护进程")
	}
	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer cancel()
	supervisor := release.Supervisor{Root: root, Services: stageDriver{root: root, group: fmt.Sprintf("gui/%d", os.Getuid())}}
	for {
		if err := supervisor.Tick(ctx); err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "演练升级看护", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(2 * time.Second):
		}
	}
}
