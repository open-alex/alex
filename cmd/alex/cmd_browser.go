package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/open-alex/alex/internal/browser"
	"github.com/open-alex/alex/internal/say"
)

func runBrowserCmd(ctx context.Context, args []string) error {
	const usage = "usage: alex browser install | login --dir <node directory> <url> | save --dir <node directory>"
	if len(args) == 0 {
		return errors.New(usage)
	}
	if args[0] == "install" {
		return browser.Install(ctx)
	}
	fs := flag.NewFlagSet("browser "+args[0], flag.ContinueOnError)
	dir := fs.String("dir", "", "directory of the node")
	session := fs.String("session", "", "session id")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *dir == "" {
		return errors.New(usage)
	}
	switch {
	case args[0] == "serve" && *session != "":
		return browser.Serve(ctx, os.Stdin, os.Stdout, *dir, *session)
	case args[0] == "login" && fs.NArg() == 1:
		if err := browser.Login(*dir, fs.Arg(0)); err != nil {
			return err
		}
		fmt.Println(say.T("登录窗口已经在这台设备上打开"))
		return nil
	case args[0] == "save":
		if err := browser.Save(*dir); err != nil {
			return err
		}
		fmt.Println(say.T("登录已经存好，这台设备上的对话都能用"))
		return nil
	}
	return errors.New(usage)
}
