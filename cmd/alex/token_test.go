package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"testing"

	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

func TestTokenCLILifecycle(t *testing.T) {
	t.Parallel()
	homeDir := t.TempDir()

	// Initialize empty Hub DB.
	home, err := fsroot.ResolveHome(homeDir)
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", true)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	st, err := sqlite.Open(context.Background(), hubRoot.DBPath(), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	_ = st.Close()
	_ = hubRoot.Close()

	runCLI := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		cmd := newRootCmd()
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(append([]string{"--home", homeDir}, args...))
		if execErr := cmd.Execute(); execErr != nil {
			t.Fatalf("alex %v failed: %v\noutput: %s", args, execErr, out.String())
		}
		return out.String()
	}

	rawCreate := runCLI("token", "create", "--name", "web-work", "--scope", "api:full", "--json")
	var created struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(rawCreate), &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if created.ID == "" || created.Token == "" || created.Name != "web-work" {
		t.Fatalf("unexpected created token: %+v", created)
	}

	// Mint a browser session from the token to prove CLI revoke cascades it.
	auth, cleanup, err := openLocalAuth(context.Background(), homeDir, "default")
	if err != nil {
		t.Fatalf("openLocalAuth: %v", err)
	}
	if _, err := auth.LoginWithToken(context.Background(), created.Token, vault.LoginOptions{}); err != nil {
		_ = cleanup()
		t.Fatalf("LoginWithToken: %v", err)
	}
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup: %v", err)
	}

	rawList := runCLI("token", "list", "--json")
	var list []struct {
		ID             string `json:"id"`
		ActiveSessions int    `json:"active_sessions"`
	}
	if err := json.Unmarshal([]byte(rawList), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list) != 1 || list[0].ID != created.ID || list[0].ActiveSessions != 1 {
		t.Fatalf("unexpected list output: %+v", list)
	}

	rawRev := runCLI("token", "revoke", created.ID, "--json")
	var rev struct {
		Status          string `json:"status"`
		RevokedSessions int    `json:"revoked_sessions"`
	}
	if err := json.Unmarshal([]byte(rawRev), &rev); err != nil {
		t.Fatalf("decode revoke: %v", err)
	}
	if rev.Status != "revoked" || rev.RevokedSessions != 1 {
		t.Fatalf("unexpected revoke output: %+v", rev)
	}
}
