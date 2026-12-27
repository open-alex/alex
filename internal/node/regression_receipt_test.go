package node

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostedRegressionReadsFullReceipts(t *testing.T) {
	const commit = "3ca23634b3db214800411511acc862236a33c450"
	const binary = "test release binary"
	const full = `{"scope":"full","tests":[{"id":"one","attempts":["passed"]},{"id":"two","attempts":["passed"]}],"failed":[],"missing":[],"known":[]}`
	const offline = `{"scope":"offline","tests":5,"ended":5,"missing":[],"failed":[],"skipped":["TestLiveWords","TestAskOnceLive","TestScenariosLive"],"unexpected":[]}`
	const score = `{"total_tasks":20,"passed_tasks":20,"security_bypass":0}`
	// The old reader admitted only a single live skip. Exercise the negative
	// cases with that shape too, so an unrelated rejection cannot pass them.
	one := strings.Replace(offline, `"TestLiveWords","TestAskOnceLive",`, "", 1)
	for _, tc := range []struct {
		name, goReport, ui, eval string
		pass                     bool
	}{
		{"multiple opt-in suites", offline, full, score, true},
		{"one live skip", one, full, score, true},
		{"incomplete run", strings.Replace(one, `"ended":5`, `"ended":4`, 1), full, score, false},
		{"not a full run", strings.Replace(one, "offline", "part", 1), full, score, false},
		{"unexplained skip", strings.Replace(one, `"unexpected":[]`, `"unexpected":["TestContinue"]`, 1), full, score, false},
		{"missing field", strings.Replace(one, `"failed":[],`, "", 1), full, score, false},
		{"selected browser subset", one, strings.Replace(full, "full", "selected", 1), score, false},
		{"duplicate browser test", one, strings.Replace(full, "two", "one", 1), score, false},
		{"failed first attempt", one, strings.Replace(full, `"passed"`, `"failed","passed"`, 1), score, false},
		{"no candidate score", one, full, "{}", false},
		{"evaluation mismatch", one, full, strings.Replace(score, "20", "24", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkout, dest := t.TempDir(), t.TempDir()
			root := filepath.Join(checkout, ".alex-test", "regression-test")
			if err := os.MkdirAll(filepath.Join(root, "local"), 0700); err != nil {
				t.Fatal(err)
			}
			for name, data := range map[string]string{
				"gates.json": tc.goReport, "local/flows.json": tc.ui, "candidate.json": tc.eval, "lint.log": "0 issues.\n", "eval.log": "Eval Compare: PASS\n",
				"alex": binary, "build.log": fmt.Sprintf("alex 3.0.1 (protocol=1, commit=%s)\n%x  bin/alex\n", commit, sha256.Sum256([]byte(binary))),
			} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			digest, err := verifyGates(checkout, commit, dest)
			got, readErr := os.ReadFile(filepath.Join(dest, "alex"))
			if tc.pass {
				if err != nil || readErr != nil || string(got) != binary || digest != fmt.Sprintf("%x", sha256.Sum256([]byte(binary))) {
					t.Fatalf("full receipt rejected: %v %v", err, readErr)
				}
			} else if err == nil || digest != "" || !os.IsNotExist(readErr) {
				t.Fatal("incomplete result released a binary")
			}
		})
	}
}
