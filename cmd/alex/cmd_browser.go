package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/open-alex/alex/internal/browser"
	"github.com/open-alex/alex/internal/node"
)

func runBrowserCmd(ctx context.Context, args []string) error {
	const usage = "usage: alex browser install"
	if len(args) == 0 {
		return errors.New(usage)
	}
	if args[0] == "install" {
		return browser.Install(ctx)
	}
	fs := flag.NewFlagSet("browser "+args[0], flag.ContinueOnError)
	dir := fs.String("dir", "", "directory of the node")
	session := fs.String("session", "", "session id")
	talk := fs.String("talk", "", "conversation id")
	stay := fs.Bool("stay", false, "")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	switch {
	case *dir == "":
	case args[0] == "serve" && *session != "" && *talk != "":
		return browser.Serve(ctx, os.Stdin, os.Stdout, *dir, *session, *talk)
	case args[0] == "keep":
		return keepBrowser(ctx, *dir, *stay)
	}
	return errors.New(usage)
}

// keepBrowser has the browser of this device. It first starts itself anew and leaves,
// as keepTerminal does: the one that stays belongs to no other program.
func keepBrowser(ctx context.Context, dir string, stay bool) error {
	if stay {
		socket, err := node.ShortSocketPath("browser|" + dir)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		return browser.Keep(ctx, dir, socket)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(browser.KeeperLog(dir)), 0o700); err != nil {
		return err
	}
	log, err := os.OpenFile(browser.KeeperLog(dir), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	cmd := exec.Command(exe, "browser", "keep", "--stay", "--dir", dir) // #nosec G204 -- this program itself
	cmd.Dir, _ = os.UserHomeDir()
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
