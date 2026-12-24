package protocol

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A program that failed quotes its own command line and its own paths.
func TestAReportShowsNeitherSecretsNorTheHomeDirectory(t *testing.T) {
	home := filepath.Join(t.TempDir(), "deep")
	t.Setenv("HOME", home)
	if got, err := os.UserHomeDir(); err != nil || got != home {
		t.Skip("the home directory is not taken from HOME here")
	}
	const key = "Tr0ub4dor-made-up"
	for text, want := range map[string]string{
		"401: password=" + key: "401: password=[REDACTED]",
		"cannot reach postgres://ops:" + key + "@db.example/app":             "cannot reach postgres://ops:[REDACTED]@db.example/app",
		"curl -H 'Authorization: Bearer " + key + "' failed":                 "curl -H 'Authorization: [REDACTED]' failed",
		"open /Users/lin/work/site/config.toml: no such file":                "open ~/work/site/config.toml: no such file",
		"open /home/lin: permission denied":                                  "open ~: permission denied",
		`{"file":"/Users/lin.wei/a.txt"}`:                                    `{"file":"~/a.txt"}`,
		"看 file:///Users/lin/a.txt，还有 /Users/lin/b.txt":                      "看 file://~/a.txt，还有 ~/b.txt",
		"open " + home + "/work/a.txt":                                       "open ~/work/a.txt",
		"open " + home + "er/a.txt":                                          "open " + home + "er/a.txt",
		"GET https://a.example/home/lin/x returned 500, see /Users/Shared/x": "GET https://a.example/home/lin/x returned 500, see /Users/Shared/x",
		"You've hit your usage limit.":                                       "You've hit your usage limit.",
	} {
		if got := ScrubReport(text); got != want {
			t.Errorf("%s\nbecame %s\nwant   %s", text, got, want)
		} else if ScrubReport(got) != got {
			t.Errorf("a second pass changes %s", got)
		}
	}
	if got := ScrubReport(strings.Repeat("x", 500) + " token=" + key); strings.Contains(got, "Tr0ub") || !strings.HasPrefix(got, "xxx") {
		t.Error(got)
	}
}
