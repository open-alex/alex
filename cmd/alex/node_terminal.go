package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/open-alex/alex/internal/terminal"
)

// keepTerminal runs the program of a terminal that the owner has on his page. It first
// starts itself anew and leaves: the one that stays belongs to no other program, so
// neither the end of the device program nor an upgrade takes it along.
func keepTerminal(ctx context.Context, args []string) error {
	if len(args) == 1 {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		log, err := os.OpenFile(filepath.Join(filepath.Dir(args[0]), "terminal.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer func() { _ = log.Close() }()
		cmd := exec.Command(exe, "node", "terminal", "--stay", args[0]) // #nosec G204 -- this program itself
		cmd.Stdout, cmd.Stderr = log, log
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			return err
		}
		return cmd.Process.Release()
	}
	if len(args) != 2 || args[0] != "--stay" {
		return fmt.Errorf("usage: alex node terminal <file>")
	}
	spec, err := terminal.Load(args[1])
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { // without its file no device program will find it any more
		for ctx.Err() == nil {
			time.Sleep(10 * time.Second)
			if _, err := os.Stat(args[1]); os.IsNotExist(err) {
				stop()
			}
		}
	}()
	return terminal.Keep(ctx, spec)
}
