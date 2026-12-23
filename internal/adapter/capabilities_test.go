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
		{"acceptEdits", domain.PermAcceptEdits},
		{"accept-edits", domain.PermAcceptEdits},
		{"accept_edits", domain.PermAcceptEdits},
		{"auto_edit", domain.PermAcceptEdits},
		{"readonly", domain.PermPlan},
		{"read-only", domain.PermPlan},
		{"plan", domain.PermPlan},
		{"bypassPermissions", domain.PermBypass},
		{"yolo", domain.PermBypass},
		{"full_auto", domain.PermBypass},
		{"danger-full-access", domain.PermBypass},
		{"unknown-mode", domain.PermDefault},
	}
	for _, tc := range cases {
		if got := NormalizePermissionMode(tc.in); got != tc.want {
			t.Errorf("NormalizePermissionMode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTranslatePermissionMatrix(t *testing.T) {
	codexBypass := TranslatePermission(domain.HarnessCodex, "yolo")
	if codexBypass.Canonical != domain.PermBypass || codexBypass.NativeMode != "danger-full-access" || codexBypass.Degraded {
		t.Fatalf("unexpected codex bypass: %+v", codexBypass)
	}
	codexEdit := TranslatePermission(domain.HarnessCodex, "acceptEdits")
	if codexEdit.Canonical != domain.PermAcceptEdits || !codexEdit.Degraded || codexEdit.Note == "" {
		t.Fatalf("expected degraded codex accept_edits with note, got %+v", codexEdit)
	}
	ccEdit := TranslatePermission(domain.HarnessCC, "accept_edits")
	if ccEdit.NativeMode != "acceptEdits" || ccEdit.Degraded {
		t.Fatalf("unexpected claude accept_edits: %+v", ccEdit)
	}
	for mode, native := range map[domain.PermissionMode]string{"default": "default", "acceptEdits": "accept-edits"} {
		if agy := TranslatePermission(domain.HarnessAgy, mode); agy.NativeMode != native || !agy.Degraded || !strings.Contains(agy.Note, "不能中途问你") {
			t.Fatalf("agy pretends it can ask: %+v", agy)
		}
	}
	piPlan := TranslatePermission(HarnessPi, "readonly")
	if piPlan.Canonical != domain.PermPlan || !piPlan.Degraded {
		t.Fatalf("unexpected pi plan: %+v", piPlan)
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
		"ultra":      "max",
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
	if tr := TranslateEffort(HarnessPi, "", "ultra"); tr.Canonical != "max" || tr.Native != "high" || !tr.Degraded {
		t.Errorf("expected pi ultra->max->high degraded, got %+v", tr)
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
		if len(h.Permissions) != 4 {
			t.Errorf("harness %s expected 4 permission entries, got %d", h.Harness, len(h.Permissions))
		}
		if len(h.Efforts) != 7 {
			t.Errorf("harness %s expected 7 effort entries, got %d", h.Harness, len(h.Efforts))
		}
	}
	for _, want := range []domain.HarnessKind{domain.HarnessCodex, domain.HarnessCC, domain.HarnessAgy, HarnessPi} {
		if !seen[want] {
			t.Errorf("missing harness %q in capabilities matrix", want)
		}
	}
}
