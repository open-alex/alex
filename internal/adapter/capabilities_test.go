package adapter

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestNormalizePermissionModeAliases(t *testing.T) {
	cases := []struct {
		in   domain.PermissionMode
		want domain.PermissionMode
	}{
		{"", domain.PermDefault},
		{"default", domain.PermDefault},
		{"on-request", domain.PermDefault},
		{"acceptEdits", domain.PermAuto},
		{"accept-edits", domain.PermAuto},
		{"accept_edits", domain.PermAuto},
		{"auto_edit", domain.PermAuto},
		{"readonly", domain.PermPlan},
		{"read-only", domain.PermPlan},
		{"plan", domain.PermPlan},
		{"bypassPermissions", domain.PermBypass},
		{"yolo", domain.PermBypass},
		{"full_auto", domain.PermBypass},
		{"danger-full-access", domain.PermBypass},
		{"auto", domain.PermAuto},
		{"full_access", domain.PermBypass},
		{"unknown-mode", domain.PermDefault},
	}
	for _, tc := range cases {
		if got := NormalizePermissionMode(tc.in); got != tc.want {
			t.Errorf("NormalizePermissionMode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// What every program is started with in each tier.
func TestTranslatePermissionMatrix(t *testing.T) {
	codex := func(sandbox, policy, reviewer string) string {
		return "sandbox=" + sandbox + " approvalPolicy=" + policy + " approvalsReviewer=" + reviewer
	}
	for harness, want := range map[domain.HarnessKind][4]string{ // ask, auto, full access, read-only
		domain.HarnessCC:    {"--permission-mode default", "--permission-mode auto", "--permission-mode bypassPermissions", "--permission-mode plan"},
		domain.HarnessCodex: {codex("read-only", "on-request", "user"), codex("workspace-write", "on-request", "auto_review"), codex("danger-full-access", "never", "user"), codex("read-only", "on-request", "user")},
		domain.HarnessAgy:   {"", "--mode auto", "--dangerously-skip-permissions", "--mode plan"},
		HarnessPi:           {"--no-tools --no-mcp", "--no-tools --no-mcp", "--no-tools --no-mcp", "--no-tools --no-mcp"},
	} {
		for i, mode := range []domain.PermissionMode{domain.PermDefault, domain.PermAuto, domain.PermBypass, domain.PermPlan} {
			got := TranslatePermission(harness, mode)
			if args := strings.Join(got.NativeArgs, " "); args != want[i] || got.Canonical != mode {
				t.Errorf("%s in %s starts with %q, want %q", harness, mode, args, want[i])
			}
			if got.Note == "" && mode != domain.PermPlan {
				t.Errorf("%s in %s does not say what it means", harness, mode)
			}
		}
		// What Alex does not know is never taken for more than asking.
		if got := TranslatePermission(harness, "whatever"); strings.Join(got.NativeArgs, " ") != want[0] {
			t.Errorf("%s starts with %q in a tier nobody knows", harness, got.NativeArgs)
		}
	}
	if ask := TranslatePermission(domain.HarnessAgy, domain.PermDefault); !ask.Degraded || !strings.Contains(ask.Note, "动手之前不会问你") {
		t.Fatalf("agy pretends it can ask: %+v", ask)
	}
	if pi := TranslatePermission(HarnessPi, "readonly"); pi.Canonical != domain.PermPlan || !pi.Degraded {
		t.Fatalf("unexpected pi plan: %+v", pi)
	}
}

func TestNormalizeAndTranslateEffort(t *testing.T) {
	normCases := map[string]string{
		"":           "default",
		"auto":       "default",
		"off":        "none",
		"minimal":    "low",
		"med":        "medium",
		"high":       "high",
		"extra-high": "xhigh",
		"ultra":      "ultra",
		"persistent": "max",
		"bogus":      "default",
	}
	for in, want := range normCases {
		if got := NormalizeCanonicalEffort(in); got != want {
			t.Errorf("NormalizeCanonicalEffort(%q) = %q, want %q", in, got, want)
		}
	}

	if tr := TranslateEffort(domain.HarnessCC, "", "none"); tr.Native != "low" || !tr.Degraded {
		t.Errorf("expected cc none->low degraded, got %+v", tr)
	}
	if tr := TranslateEffort(domain.HarnessCodex, "", "none"); tr.Native != "low" || !tr.Degraded {
		t.Errorf("expected codex none->low degraded, got %+v", tr)
	}
	if tr := TranslateEffort(HarnessPi, "", "xhigh"); tr.Native != "high" || !tr.Degraded {
		t.Errorf("expected pi xhigh->high degraded, got %+v", tr)
	}
	if tr := TranslateEffort(HarnessPi, "", "ultra"); tr.Canonical != "ultra" || tr.Native != "high" || !tr.Degraded {
		t.Errorf("expected pi ultra->max->high degraded, got %+v", tr)
	}
	if tr := TranslateEffort(domain.HarnessCodex, "", "ultra"); tr.Native != "ultra" || tr.Degraded {
		t.Errorf("expected codex to keep ultra, got %+v", tr)
	}
	if tr := TranslateEffort(domain.HarnessCC, "", "ultra"); tr.Native != "max" || !tr.Degraded {
		t.Errorf("expected cc ultra->max degraded, got %+v", tr)
	}
	if tr := TranslateEffort(domain.HarnessAgy, "gemini-4-neon-xhigh", "ultra"); tr.Native != "" {
		t.Errorf("expected no effort beside an agy model, got %+v", tr)
	}
	if tr := TranslateEffort(domain.HarnessAgy, "", "high"); tr.Native != "high" || tr.Degraded {
		t.Errorf("expected agy high non-degraded, got %+v", tr)
	}
	if tr := TranslateEffort(domain.HarnessCodex, "", "default"); tr.Native != "" || tr.Degraded {
		t.Errorf("expected default effort empty native, got %+v", tr)
	}
}

func TestBuildCapabilitiesMatrix(t *testing.T) {
	matrix := BuildCapabilitiesMatrix()
	if len(matrix) != 4 {
		t.Fatalf("expected 4 harnesses in matrix, got %d", len(matrix))
	}
	seen := make(map[domain.HarnessKind]bool, len(matrix))
	for _, h := range matrix {
		seen[h.Harness] = true
		if len(h.Permissions) != 3 {
			t.Errorf("harness %s expected the three tiers, got %d", h.Harness, len(h.Permissions))
		}
		if len(h.Efforts) != 8 {
			t.Errorf("harness %s expected 8 effort entries, got %d", h.Harness, len(h.Efforts))
		}
	}
	for _, want := range []domain.HarnessKind{domain.HarnessCodex, domain.HarnessCC, domain.HarnessAgy, HarnessPi} {
		if !seen[want] {
			t.Errorf("missing harness %q in capabilities matrix", want)
		}
	}
}
