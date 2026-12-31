package hub

import (
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/store"
)

// The labelled examples, put to a real model. Run it when the rules for writing change.
// ALEX_WRITER is a shell command that reads the prompt and prints the answer. The
// examples are invented, so any model may see them. One that is debatable may fail:
// compare the number with the one from before the change.
func TestLiveLearnExamples(t *testing.T) {
	writer := os.Getenv("ALEX_WRITER")
	if writer == "" {
		t.Skip("needs a real model")
	}
	raw, err := os.ReadFile("testdata/learning_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Title, Project, Reply, Before, Excerpt, After, Want string
		Report                                              bool
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			in := store.LearnSource{At: "2027-01-01", Title: c.Title, Project: c.Project, Reply: c.Reply, Body: c.Before + c.Excerpt + c.After}
			if c.Report {
				in.Product = "example"
			}
			material, _ := json.Marshal(learnMaterial(in, nil, nil))
			ask := exec.CommandContext(t.Context(), "sh", "-c", writer)
			ask.Dir, ask.Stdin = t.TempDir(), strings.NewReader(writePrompt(learnTask, learnShape, string(material)))
			out, err := ask.Output()
			if err != nil {
				t.Skip("not measured:", err)
			}
			notes, err := readNotes(string(out))
			if err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			if (c.Want == "skip") == (len(notes) > 0) {
				t.Errorf("want %s of %q, got %+v", c.Want, in.Body, notes)
			}
		})
	}
}
