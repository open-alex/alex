package node

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/version"
)

func TestDeviceUpdateTrust(t *testing.T) {
	current := version.Info{Version: "3.0.20", Commit: strings.Repeat("1", 40)}
	for _, tc := range []struct {
		url                 string
		enabled, local, yes bool
	}{
		{"wss://example.invalid/ws/node", false, false, false},
		{"wss://example.invalid/ws/node", true, true, false},
		{"ws://192.0.2.10/ws/node", true, false, false},
		{"ws://127.0.0.1/ws/node", true, false, true},
		{"wss://example.invalid/ws/node", true, false, true},
	} {
		d := Daemon{cfg: DaemonConfig{AllowUpdate: tc.enabled, InHub: tc.local, HubWSURL: tc.url}}
		if (d.updatePlatform(current) != "") != tc.yes {
			t.Fatal(tc)
		}
	}
}

func TestRejectedUpdateSaysWhyNotWhere(t *testing.T) {
	_, err := os.CreateTemp(filepath.Join(t.TempDir(), "gone"), "x")
	if got := rejectedUpdate(err).Error(); got != protocol.UpdateRejected+": no such file or directory" {
		t.Fatal(got)
	}
}

func TestDeviceUpdateProgram(t *testing.T) {
	home := t.TempDir()
	for file, text := range map[string]string{
		"go.mod":           "module github.com/open-alex/alex\n\ngo 1.23\n",
		"cmd/alex/main.go": "package main\nfunc main(){}\n",
	} {
		path := filepath.Join(home, file)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := version.Info{Version: "3.0.9", Commit: strings.Repeat("a", 40)}
	next := version.Info{Version: "3.0.10", Commit: strings.Repeat("b", 40)}
	build := func(name string, v version.Info) []byte {
		args := "-X github.com/open-alex/alex/internal/version.Version=" + v.Version + " -X github.com/open-alex/alex/internal/version.Commit=" + v.Commit
		cmd := exec.CommandContext(t.Context(), "go", "build", "-ldflags", args, "-o", name, "./cmd/alex")
		cmd.Dir = home
		cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		b, err := os.ReadFile(filepath.Join(home, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	before, after := build("alex", old), build("new", next)
	exe := filepath.Join(home, "alex")
	target := domain.BootstrapTarget{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Version: next.Version, Commit: next.Commit, SHA256: fmt.Sprintf("%x", sha256.Sum256(after)), SizeBytes: int64(len(after))}
	var recv programTransfer
	transfer := func(target domain.BootstrapTarget, content []byte) error {
		defer recv.discard()
		q := protocol.DeviceUpdate{Target: target, FromCommit: old.Commit}
		for len(content) > 0 {
			n := min(len(content), protocol.UpdateBlockSize)
			q.Block = content[:n]
			if err := recv.receive(exe, q, old); err != nil {
				return err
			}
			q.Offset += int64(n)
			content = content[n:]
		}
		q.Block = nil
		return recv.receive(exe, q, old)
	}
	for _, fail := range []string{"commit", "platform", "version", "downgrade", "missing", "tamper"} {
		r, b := target, after
		switch fail {
		case "commit":
			r.Commit = strings.Repeat("d", 40)
		case "platform":
			r.GOOS = "unknown"
		case "version":
			r.Version = "3.0.11"
		case "downgrade":
			r.Version = "3.0.7"
		case "missing":
			b = b[:len(b)-1]
		case "tamper":
			r.SHA256 = strings.Repeat("f", 64)
		}
		if err := transfer(r, b); err == nil {
			t.Errorf("accepted %s", fail)
		}
		if cur, err := os.ReadFile(exe); err != nil || sha256.Sum256(cur) != sha256.Sum256(before) {
			t.Fatalf("replaced on %s", fail)
		}
	}
	if err := os.WriteFile(exe+".previous", []byte("not a backup"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := transfer(target, after); err == nil {
		t.Fatal("overwrote unrelated backup")
	}
	if data, err := os.ReadFile(exe + ".previous"); err != nil || string(data) != "not a backup" {
		t.Fatal("original backup changed")
	}
	if err := os.Remove(exe + ".previous"); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(exe, exe+".previous"); err != nil {
		t.Fatal(err)
	} // power loss just before replacement
	if err := transfer(target, after); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]byte{exe: after, exe + ".previous": before} {
		data, err := os.ReadFile(name)
		if err != nil || sha256.Sum256(data) != sha256.Sum256(want) {
			t.Fatal("wrong installed or backup program")
		}
	}
	if err := transfer(target, after); err == nil {
		t.Fatal("stale session replaced new version")
	}
	if entries, _ := filepath.Glob(filepath.Join(home, ".alex-update-*")); len(entries) > 0 {
		t.Fatal(entries)
	}
}

func TestDeviceUpdateRejectsUntrustedPaths(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "release")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "alex")
	if err := os.WriteFile(path, []byte("program"), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(name string, ok bool) {
		t.Helper()
		f, err := version.OpenProgram(name)
		if f != nil {
			_ = f.Close()
		}
		if (err == nil) != ok {
			t.Fatalf("%s %v", name, err)
		}
	}
	check(path, true)
	check("bin/alex", false)
	if err := os.Symlink(dir, filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	check(filepath.Join(home, "link", "alex"), false)
	if err := os.Symlink(path, filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	check(filepath.Join(dir, "other"), false)
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	check(path, false)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0666); err != nil {
		t.Fatal(err)
	}
	check(path, false)
}
