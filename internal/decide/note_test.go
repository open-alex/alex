package decide

import (
	"context"
	_ "embed"
	"encoding/json"
	"os"
	"testing"
	"time"
)

//go:embed testdata/note_cases.json
var noteCases []byte

//go:embed testdata/ask_cases.json
var askCases []byte

type askCase struct{ Done, From, Other, Asked, Want string }

// What several conversations ask of him. Most are two things that look like one, and every pair
// where one is a part of the other stands there both ways round. With ALEX_ASK_SET a local model
// sits it: to take something for settled that is not fails.
func TestAskSet(t *testing.T) {
	var cases []askCase
	if err := json.Unmarshal(askCases, &cases); err != nil {
		t.Fatal(err)
	}
	wants, seen := map[string]int{}, map[askCase]bool{}
	for _, c := range cases {
		if c.Done == "" || c.From == "" || c.Other == "" || c.Asked == "" || seen[c] || c.Want != NothingLeft && c.Want != "open" {
			t.Errorf("useless case %+v", c)
		}
		seen[c] = true
		wants[c.Want]++
	}
	if len(wants) != 2 {
		t.Fatalf("one-sided set: %v", wants)
	}
	if os.Getenv("ALEX_ASK_SET") == "" {
		return
	}
	endpoint := localExam(t, "ALEX_ASK_SET", &cases)
	found := 0
	for _, c := range cases {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		a, err := endpoint.Ask(ctx, Covers(ToDo{c.From, c.Done}, ToDo{c.Asked, c.Other}))
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		switch settled := a.Choice == NothingLeft && a.Sure >= CoversSure; {
		case settled && c.Want == NothingLeft:
			found++
		case settled:
			t.Errorf("%q was taken to settle %q at %.4f", c.Done, c.Other, a.Sure)
		}
	}
	t.Logf("found %d of %d that are settled", found, wants[NothingLeft])
}

type noteCase struct{ Earlier, Now, Want string }

// The set must stay usable without a model: complete, unambiguous and with both
// answers. With ALEX_NOTE_SET=testdata/note_cases.json and a loopback
// ALEX_EXAM_URL a local model sits it, too: a missed rewording is reported,
// joining two different matters fails.
func TestNoteSet(t *testing.T) {
	var cases []noteCase
	if err := json.Unmarshal(noteCases, &cases); err != nil {
		t.Fatal(err)
	}
	seen, wants := map[[2]string]bool{}, map[string]int{}
	for _, c := range cases {
		pair := [2]string{c.Earlier, c.Now}
		if c.Earlier == "" || c.Now == "" || c.Earlier == c.Now || seen[pair] {
			t.Errorf("useless pair %q", pair)
		}
		seen[pair] = true
		wants[c.Want]++
		known := false
		for _, o := range SameNote(c.Earlier, c.Now).Options {
			known = known || o.ID == c.Want
		}
		if !known {
			t.Errorf("no such answer: %q", c.Want)
		}
	}
	if len(wants) != 2 {
		t.Fatalf("one-sided set: %v", wants)
	}
	if os.Getenv("ALEX_NOTE_SET") != "" {
		sitNoteExam(t)
	}
}

func sitNoteExam(t *testing.T) {
	t.Helper()
	var cases []noteCase
	endpoint := localExam(t, "ALEX_NOTE_SET", &cases)
	found, same := 0, 0
	for _, c := range cases {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		a, err := endpoint.Ask(ctx, SameNote(c.Earlier, c.Now))
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		joined := a.Choice == Same && a.Sure >= SameNoteSure
		if c.Want == Same {
			same++
			if joined {
				found++
			}
		} else if joined {
			t.Errorf("joined %q and %q at %.4f", c.Earlier, c.Now, a.Sure)
		}
	}
	t.Logf("found %d of %d rewordings", found, same)
}
