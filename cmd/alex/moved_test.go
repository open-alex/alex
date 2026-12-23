package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
)

// station runs a Hub, and talks to it the way the page does.
type station struct {
	*testing.T
	url  string
	stop func()
}

func start(t *testing.T, run func(context.Context) error) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	return func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func serve(t *testing.T, home string, flags ...string) station {
	t.Helper()
	addr := freeLoopbackAddr(t)
	s := station{T: t, url: "http://" + addr}
	s.stop = start(t, func(ctx context.Context) error {
		return runHubCmd(ctx, appConfig{Home: home}, append([]string{"serve", "--addr", addr, "--local-harnesses", "fake"}, flags...))
	})
	return s
}

func (s station) until(what string, ok func() bool) {
	s.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			s.Fatal("still waiting for ", what)
		}
	}
}

func (s station) online() bool {
	var status struct {
		Online int `json:"nodes_online"`
	}
	return httpDoJSON(s.Context(), http.MethodGet, s.url+"/api/v1/status", nil, &status) == nil && status.Online > 0
}

// say sends a sentence and waits for its answer.
func (s station) say(thread domain.ThreadID, text string) domain.ThreadID {
	s.Helper()
	s.until("the device", s.online)
	var sent hub.SendResult
	if err := httpDoJSON(s.Context(), http.MethodPost, s.url+"/api/v1/chat/send", hub.SendRequest{
		Channel: "web", ExternalChatID: "main", ThreadID: thread, Harness: domain.HarnessFake, Prompt: text,
	}, &sent); err != nil {
		s.Fatal(err)
	}
	s.until("an answer to "+text, func() bool {
		var detail struct {
			Thread   struct{ Status string }
			Messages []domain.Message `json:"messages"`
		}
		if err := httpDoJSON(s.Context(), http.MethodGet, s.url+"/api/v1/threads/"+string(sent.ThreadID), nil, &detail); err != nil {
			return false
		}
		for _, m := range detail.Messages {
			if m.SenderType != "user" && strings.Contains(m.Content, "ack: "+text) {
				return true
			}
		}
		return false
	})
	return sent.ThreadID
}

func command(t *testing.T, home string, args ...string) {
	t.Helper()
	if err := runHubCmd(t.Context(), appConfig{Home: home}, args); err != nil {
		t.Fatal(err)
	}
}

func TestARestoredHubAnswersInTheSameConversation(t *testing.T) {
	old, moved, bundle := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "backup.zip")
	command(t, old, "init")
	before := serve(t, old)
	thread := before.say("", "换机前第一句")
	before.say(thread, "换机前第二句")
	before.stop()
	command(t, old, "backup", "--out", bundle)

	command(t, moved, "restore", "--from", bundle)
	after := serve(t, moved)
	defer after.stop()
	after.say(thread, "换机后第一句")
}

func TestThisMachineComesBackWithoutItsFiles(t *testing.T) {
	for _, lost := range []string{"token", ""} {
		t.Run("lost "+lost, func(t *testing.T) {
			home := t.TempDir()
			command(t, home, "init")
			first := serve(t, home)
			thread := first.say("", "丢之前")
			first.stop()
			if err := os.RemoveAll(filepath.Join(home, "nodes", "local", lost)); err != nil {
				t.Fatal(err)
			}
			again := serve(t, home)
			defer again.stop()
			again.say(thread, "丢之后")
		})
	}
}

// The device of this machine may also run on its own, next to the Hub.
func TestADeviceNextToTheHubComesBackWithoutItsToken(t *testing.T) {
	home := t.TempDir()
	cfg := appConfig{Home: home}
	command(t, home, "init")
	if err := runNodeCmd(t.Context(), cfg, []string{"pair", "--name", "desk"}); err != nil {
		t.Fatal(err)
	}
	s := serve(t, home, "--local-node=false")
	defer s.stop()
	up := func(home string) error {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		return runNodeCmd(ctx, appConfig{Home: home}, []string{"up", "--name", "desk", "--harnesses", "fake", "--hub-url", s.url})
	}
	if err := os.Remove(filepath.Join(home, "nodes", "desk", "token")); err != nil {
		t.Fatal(err)
	}
	// Any other computer has to be paired again, and is told so.
	if err := up(t.TempDir()); err == nil || !strings.Contains(err.Error(), "--pair-token") {
		t.Fatal(err)
	}
	stop := start(t, func(ctx context.Context) error {
		return runNodeCmd(ctx, cfg, []string{"up", "--name", "desk", "--harnesses", "fake", "--hub-url", s.url})
	})
	defer stop()
	s.say("", "凭据丢过一次")
}
