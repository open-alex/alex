package driver

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSandboxDeniesNodeLogsAndSiblingWorkspaces(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	alexHome := filepath.Join(base, "alex")
	nodeLogs := filepath.Join(alexHome, "nodes", "node-1", "logs")
	wsRoot := filepath.Join(alexHome, "nodes", "node-1", "hubs", "default", "workspaces")
	myWorkdir := filepath.Join(wsRoot, "default", "owner", "work", "proj", "runs", "run-mine", "app")
	siblingWorkdir := filepath.Join(wsRoot, "default", "owner", "personal", "proj", "runs", "run-other", "secret")
	for _, d := range []string{nodeLogs, myWorkdir, siblingWorkdir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	cfg := SandboxConfig{
		AlexHome:          alexHome,
		NodeID:            "node-1",
		HubRef:            "default",
		WorkspacesRoot:    wsRoot,
		AllowedWritePaths: []string{myWorkdir},
		ReadOnly:          false,
	}

	sbpl := BuildSeatbeltProfile(cfg)
	realLogs := resolveRealPath(nodeLogs)
	realWS := resolveRealPath(wsRoot)
	realMine := resolveRealPath(myWorkdir)

	if !strings.Contains(sbpl, `(deny file-read* file-write* (subpath "`+realLogs+`"`) {
		t.Fatalf("Seatbelt must deny nodes/<id>/logs:\n%s", sbpl)
	}
	denyWSIdx := strings.Index(sbpl, `(deny file-read* file-write* (subpath "`+realWS+`"`)
	allowMineReadIdx := strings.Index(sbpl, `(allow file-read* (subpath "`+realMine+`"`)
	allowMineWriteIdx := strings.LastIndex(sbpl, `(allow file-write* (subpath "`+realMine+`"`)
	if denyWSIdx < 0 || allowMineReadIdx < denyWSIdx || allowMineWriteIdx < denyWSIdx {
		t.Fatalf("Seatbelt must deny WorkspacesRoot then re-open ONLY current run workdir (deny=%d read=%d write=%d):\n%s",
			denyWSIdx, allowMineReadIdx, allowMineWriteIdx, sbpl)
	}

	bwrap := BuildBwrapArgs(cfg, "/bin/sh", []string{"-c", "true"})
	hasTmpfs := func(target string) bool {
		for i := 0; i+1 < len(bwrap); i++ {
			if bwrap[i] == "--tmpfs" && bwrap[i+1] == target {
				return true
			}
		}
		return false
	}
	if !hasTmpfs(realLogs) {
		t.Fatalf("bwrap must mask nodes/<id>/logs with --tmpfs: %v", bwrap)
	}
	if !hasTmpfs(realWS) {
		t.Fatalf("bwrap must mask WorkspacesRoot with --tmpfs: %v", bwrap)
	}
	if !slices.Contains(bwrap, realMine) {
		t.Fatalf("bwrap must re-bind current run workdir %s: %v", realMine, bwrap)
	}
}
