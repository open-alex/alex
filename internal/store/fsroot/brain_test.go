package fsroot_test

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store/fsroot"
)

func TestBrainStoreWriteReadSearchGitAndVisibilityIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", true)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	defer func() { _ = hubRoot.Close() }()

	brain := fsroot.NewBrainStore(hubRoot)
	scope := domain.DefaultAuthScope()
	otherScope := domain.AuthScope{TenantID: "tenant-b", UserID: "u2"}

	priv, err := brain.WriteDoc(ctx, scope, domain.BrainDoc{
		SpaceID:    "work",
		Category:   "adrs",
		Slug:       "001-payment-redis",
		Title:      "Payment Redis Failover Rule",
		Visibility: domain.VisibilityPrivate,
		Body:       "Always check sentinel quorum before restarting Redis master.",
	})
	if err != nil {
		t.Fatalf("WriteDoc private: %v", err)
	}
	pub, err := brain.WriteDoc(ctx, scope, domain.BrainDoc{
		SpaceID:    "work",
		Category:   "knowledge",
		Slug:       "redis-faq",
		Title:      "Public Redis FAQ",
		Visibility: domain.VisibilityExternalSafe,
		Body:       "Standard Redis timeout troubleshooting checklist.",
	})
	if err != nil {
		t.Fatalf("WriteDoc public: %v", err)
	}

	// Verify private doc cannot be read or discovered under external_safe visibility!
	if _, err := brain.ReadDoc(ctx, scope, priv.Path, domain.VisibilityExternalSafe); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden reading private brain doc as external_safe, got %v", err)
	}
	// Verify cross-tenant isolation: tenant-b cannot read or search default tenant's docs.
	if _, err := brain.ReadDoc(ctx, otherScope, pub.Path, domain.VisibilityPrivate); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-tenant brain read, got %v", err)
	}
	if otherHits, err := brain.SearchDocs(ctx, otherScope, "work", "Redis", domain.VisibilityPrivate, 10); err != nil || len(otherHits) != 0 {
		t.Fatalf("expected 0 cross-tenant brain hits, got %+v err=%v", otherHits, err)
	}

	gotPub, err := brain.ReadDoc(ctx, scope, pub.Path, domain.VisibilityExternalSafe)
	if err != nil || !strings.Contains(gotPub.Body, "troubleshooting") {
		t.Fatalf("expected public doc readable, got %+v err=%v", gotPub, err)
	}

	extHits, err := brain.SearchDocs(ctx, scope, "work", "Redis", domain.VisibilityExternalSafe, 10)
	if err != nil || len(extHits) != 1 || extHits[0].Path != pub.Path {
		t.Fatalf("expected only external_safe hit, got %+v err=%v", extHits, err)
	}
	allHits, err := brain.SearchDocs(ctx, scope, "work", "Redis", domain.VisibilityPrivate, 10)
	if err != nil || len(allHits) != 2 {
		t.Fatalf("expected 2 hits for private visibility, got %+v err=%v", allHits, err)
	}

	// Verify transparent Git history was committed under brain/.git.
	if _, lookErr := exec.LookPath("git"); lookErr == nil {
		out, err := exec.CommandContext(ctx, "git", "-C", filepath.Join(hubRoot.BasePath, "brain"), "log", "--oneline").CombinedOutput()
		if err != nil || !strings.Contains(string(out), "001-payment-redis") {
			t.Fatalf("expected brain/.git commit log, got out=%q err=%v", string(out), err)
		}
	}
}
