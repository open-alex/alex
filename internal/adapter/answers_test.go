package adapter

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/testprog"
)

func program(t *testing.T, body string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "cli")
	if err := testprog.WriteFile(file, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestOnlySilenceCountsAgainstAProgram(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		body string
		want bool
	}{
		"prints its version":         {"echo 1.2.3", true},
		"does not know the question": {"exit 2", true},
		"hangs":                      {"exec sleep 300", false},
		"hangs in what it started":   {"sleep 300", false},
	} {
		limit := 700 * time.Millisecond
		if tc.want { // a busy machine takes its time to start a program
			limit = 20 * time.Second
		}
		if got := Answers(t.Context(), program(t, tc.body), limit); got != tc.want {
			t.Errorf("%s: answers = %v", name, got)
		}
	}
	if !Answers(t.Context(), filepath.Join(t.TempDir(), "gone"), time.Second) {
		t.Error("a missing program is not a hanging one")
	}
}

// The npm package of a CLI is a script that starts the real program.
func TestCatalogOfAHangingProgram(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, kind := range []domain.HarnessKind{domain.HarnessCodex, domain.HarnessAgy, domain.HarnessCC} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			began := time.Now() // here, because on two cores only two of the three run at once
			if cat := ProbeHarnessCatalog(t.Context(), kind, program(t, "sleep 300")); cat.Source != Stuck {
				t.Errorf("reported as %q", cat.Source)
			}
			if took := time.Since(began); took > StartLimit+4*time.Second {
				t.Errorf("held the device up for %s", took)
			}
		})
	}
}
