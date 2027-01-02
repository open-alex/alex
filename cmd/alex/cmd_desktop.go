package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/open-alex/alex/internal/desktop"
	"github.com/open-alex/alex/internal/node"
)

// runDesktopCmd is what the program of a device runs to show its screen. It is not for
// anybody else, and leaves when that is gone.
func runDesktopCmd(args []string) error {
	if len(args) != 1 {
		return errors.New("alex desktop is run by the device itself")
	}
	if path := os.Getenv(node.PretendDesktop); path != "" {
		if args[0] == "serve" {
			return desktop.Pretend(os.Stdin, os.Stdout, path)
		}
		return json.NewEncoder(os.Stdout).Encode(desktop.Standing{State: desktop.PretendState(path), Types: true})
	}
	if err := node.StartedByDevice(); err != nil {
		return err
	}
	if err := desktop.StandAlone(); err != nil {
		return err
	}
	desktop.Log = func(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) }
	switch args[0] {
	case "serve":
		return desktop.Serve(os.Stdin, os.Stdout)
	case "state":
		return json.NewEncoder(os.Stdout).Encode(desktop.Here())
	case "ask":
		return desktop.Ask()
	}
	return errors.New("alex desktop is run by the device itself")
}
