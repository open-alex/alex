package hub

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/testprog"
)

// On a busy computer the list of processes cannot be had now and then. What the owner has
// just pressed on his page still goes through, and if it stays away nothing does.
func TestThePageIsHisThoughTheListOfProcessesFailsOnce(t *testing.T) {
	real, err := exec.LookPath("ps")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, fails, want string }{
		{"once", `[ -e "$0.ran" ] || { : >"$0.ran"; echo "not now" >&2; exit 1; }`, "200"},
		{"always", `echo "not now" >&2; exit 1`, "403"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTestHub(t)
			dir := t.TempDir()
			if err := testprog.WriteFile(filepath.Join(dir, "ps"), []byte("#!/bin/sh\n"+tc.fails+"\nexec "+real+` "$@"`+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			w := webCall(t, h, "PATCH", "/api/v1/config", map[string]any{"default_permission": "auto"}, func(r *http.Request) {
				viaLocal(r)
				r.Header.Set("X-Alex-Web", "1")
			})
			if fmt.Sprint(w.Code) != tc.want {
				t.Fatalf("%d %s, want %s", w.Code, w.Body, tc.want)
			}
		})
	}
}
