package main

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAddrListFlagRepeatAndCommaReplaceDefault(t *testing.T) {
	parse := func(args ...string) ([]string, error) {
		f := &addrListFlag{addrs: []string{"127.0.0.1:9740"}}
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		fs.Var(f, "addr", "")
		err := fs.Parse(args)
		return f.addrs, err
	}
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"default kept when flag absent", nil, []string{"127.0.0.1:9740"}},
		{"single value replaces default", []string{"--addr", "127.0.0.1:18430"}, []string{"127.0.0.1:18430"}},
		{"repeated flag", []string{"--addr", "127.0.0.1:18430", "--addr", "100.64.0.10:18430"}, []string{"127.0.0.1:18430", "100.64.0.10:18430"}},
		{"comma separated with spaces", []string{"--addr", "127.0.0.1:18430, 100.64.0.10:18430"}, []string{"127.0.0.1:18430", "100.64.0.10:18430"}},
		{"duplicates collapse", []string{"--addr", "127.0.0.1:18430,127.0.0.1:18430", "--addr", "127.0.0.1:18430"}, []string{"127.0.0.1:18430"}},
		{"ipv6", []string{"--addr", "[::1]:18430"}, []string{"[::1]:18430"}},
	}
	for _, c := range cases {
		got, err := parse(c.args...)
		if err != nil {
			t.Fatalf("%s: unexpected error %v", c.name, err)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%s: got %v want %v", c.name, got, c.want)
		}
	}
	for _, bad := range []string{"", ",", "127.0.0.1", "127.0.0.1:18430,nope"} {
		if _, err := parse("--addr", bad); err == nil {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
}

func TestListenAllIsAllOrNothing(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	free := freeLoopbackAddr(t)

	if _, err := listenAll([]string{free, busy.Addr().String()}); err == nil {
		t.Fatal("expected failure when one address is already taken")
	} else if !strings.Contains(err.Error(), busy.Addr().String()) {
		t.Fatalf("error should name the failing address, got %v", err)
	}
	// The address that did bind must have been released again.
	ln, err := net.Listen("tcp", free)
	if err != nil {
		t.Fatalf("first listener leaked after partial failure: %v", err)
	}
	_ = ln.Close()

	if _, err := listenAll(nil); err == nil {
		t.Fatal("expected failure for an empty address list")
	}
}

func TestPickLocalHubAddrPrefersLoopback(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{[]string{"100.64.0.10:18430", "127.0.0.1:18430"}, "127.0.0.1:18430"},
		{[]string{"127.0.0.1:18430", "100.64.0.10:18430"}, "127.0.0.1:18430"},
		{[]string{"100.64.0.10:18430", "[::1]:18430"}, "[::1]:18430"},
		{[]string{"100.64.0.10:18430", "0.0.0.0:18431"}, "0.0.0.0:18431"},
		{[]string{"100.64.0.10:18430", "[::]:18431"}, "[::]:18431"},
		{[]string{"100.64.0.10:18430"}, "100.64.0.10:18430"},
		{nil, ""},
	}
	for _, c := range cases {
		if got := pickLocalHubAddr(c.in); got != c.want {
			t.Fatalf("pickLocalHubAddr(%v) = %q, want %q", c.in, got, c.want)
		}
	}
	// The overlay-first order is the one that broke step 0.5: the local node
	// must still end up dialing loopback.
	if got := localHubWSURL(pickLocalHubAddr([]string{"100.64.0.10:18430", "127.0.0.1:18430"})); got != "ws://127.0.0.1:18430/ws/node" {
		t.Fatalf("local node URL = %q", got)
	}
}

func TestHubServeListensOnEveryAddr(t *testing.T) {
	a1, a2 := freeLoopbackAddr(t), freeLoopbackAddr(t)
	cfg := appConfig{Home: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runHubCmd(ctx, cfg, []string{"serve", "--addr", a1, "--addr", a2, "--local-node=false"})
	}()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("hub serve returned %v", err)
			}
		case <-time.After(15 * time.Second):
			t.Error("hub serve did not stop")
		}
	}()

	for _, a := range []string{a1, a2} {
		var status struct {
			ListenAddr     string   `json:"listen_addr"`
			ListenAddrs    []string `json:"listen_addrs"`
			LoopbackListen bool     `json:"is_loopback_listen"`
		}
		deadline := time.Now().Add(15 * time.Second)
		for {
			select {
			case err := <-done:
				t.Fatalf("hub serve exited early: %v", err)
			default:
			}
			resp, err := http.Get("http://" + a + "/api/v1/status")
			if err == nil {
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("%s: status %d: %s", a, resp.StatusCode, body)
				}
				if err := json.Unmarshal(body, &status); err != nil {
					t.Fatalf("%s: %v", a, err)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s never became reachable: %v", a, err)
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !reflect.DeepEqual(status.ListenAddrs, []string{a1, a2}) {
			t.Fatalf("%s: listen_addrs = %v, want [%s %s]", a, status.ListenAddrs, a1, a2)
		}
		if status.ListenAddr != a1 || !status.LoopbackListen {
			t.Fatalf("%s: listen_addr=%q is_loopback_listen=%v", a, status.ListenAddr, status.LoopbackListen)
		}
	}
}

func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

// An open page keeps its event stream forever. Stopping must not wait for it.
func TestHubStopsWithAPageOpen(t *testing.T) {
	addr := freeLoopbackAddr(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- runHubCmd(ctx, appConfig{Home: t.TempDir()}, []string{"serve", "--addr", addr, "--local-node=false"})
	}()
	var page *http.Response
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var err error
		if page, err = http.Get("http://" + addr + "/api/v1/events"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	defer func() { _ = page.Body.Close() }()
	if _, err := page.Body.Read(make([]byte, 64)); err != nil || page.StatusCode != http.StatusOK {
		t.Fatalf("no event stream: %d %v", page.StatusCode, err)
	}
	stopped := time.Now()
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if took := time.Since(stopped); took > 3*time.Second {
		t.Errorf("stopping took %s with a page open", took)
	}
}
