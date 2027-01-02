package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/open-alex/alex/internal/desktop"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
)

var errDesktopArgs = errors.New("alex desktop is run by the device itself")

// runDesktopCmd is what the program of a device runs to show its screen, and to see what its
// system allows. It is not for anybody else, and leaves when that is gone.
func runDesktopCmd(args []string) error {
	if len(args) == 0 || len(args) > 2 {
		return errDesktopArgs
	}
	what := ""
	if len(args) == 2 {
		what = args[1]
	}
	if path := os.Getenv(node.PretendDesktop); path != "" {
		return pretendDesktop(path, args[0], what)
	}
	if err := node.StartedByDevice(); err != nil {
		return err
	}
	out := json.NewEncoder(os.Stdout)
	switch args[0] { // these two are about the program that started this one
	case "allowed":
		all, err := desktop.Allowed()
		if err != nil {
			return err
		}
		return out.Encode(all)
	case "allow":
		return desktop.Allow(what)
	}
	if err := desktop.StandAlone(); err != nil {
		return err
	}
	desktop.Log = func(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) }
	switch args[0] {
	case "serve":
		return desktop.Serve(os.Stdin, os.Stdout)
	case "state":
		return out.Encode(desktop.Here())
	case "ask":
		return desktop.Ask(what)
	}
	return errDesktopArgs
}

func pretendDesktop(path, verb, what string) error {
	out, given := json.NewEncoder(os.Stdout), func(name string) bool { return desktop.PretendAllowed(path, name) }
	switch verb {
	case "serve":
		return desktop.Pretend(os.Stdin, os.Stdout, path)
	case "allow", "ask":
		return desktop.PretendAsk(path, what)
	case "allowed":
		files := protocol.ConsentMissing
		if given(protocol.ConsentFiles) {
			files = protocol.ConsentGiven
		}
		return out.Encode(desktop.Allowance{Files: files, Control: given(protocol.ConsentControl)})
	}
	return out.Encode(desktop.Standing{State: desktop.PretendState(path), Sees: given(protocol.ConsentScreen), Types: given(protocol.ConsentHands)})
}
