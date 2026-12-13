package main

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"runtime"
	"strings"

	"github.com/open-alex/alex/internal/driver"
	"github.com/open-alex/alex/internal/server/webui"
)

// Optional execution tools are not prerequisites for starting the Hub.
type preflightReport struct {
	WebUI        bool     `json:"web_ui"`
	Git          bool     `json:"git"`
	Sandbox      string   `json:"sandbox"`
	SandboxFound bool     `json:"sandbox_found"`
	LocalTools   []string `json:"local_tools"`
	Next         string   `json:"next"`
}

func inspectPreflight(assets fs.FS) (preflightReport, error) {
	r := preflightReport{LocalTools: []string{}, Next: "Run alex hub --help to configure the Hub."}
	index, err := fs.Stat(assets, "index.html")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return r, fmt.Errorf("inspect embedded Web UI: %w", err)
	}
	r.WebUI = err == nil && index.Mode().IsRegular() && index.Size() > 0
	if !r.WebUI {
		r.Next = "Missing embedded Web UI. Run make build from the source checkout and use ./bin/alex."
	}
	_, gitErr := exec.LookPath("git")
	r.Git = gitErr == nil
	switch runtime.GOOS {
	case "darwin":
		r.Sandbox = "sandbox-exec"
	case "linux":
		r.Sandbox = "bwrap"
	default:
		r.Sandbox = "unsupported"
	}
	if r.Sandbox != "unsupported" {
		_, lookupErr := exec.LookPath(r.Sandbox)
		r.SandboxFound = lookupErr == nil
	}
	for _, profile := range driver.DefaultProfiles() {
		if profile.Binary == "" {
			continue
		}
		if _, err := driver.ResolveBinary(profile.Binary, nil); err == nil {
			r.LocalTools = append(r.LocalTools, profile.ID)
		}
	}
	return r, nil
}

func runPreflight(out io.Writer, asJSON bool) error {
	r, err := inspectPreflight(webui.Assets())
	if err != nil {
		return err
	}
	if asJSON {
		raw, err := json.Marshal(r)
		if err != nil {
			return fmt.Errorf("encode preflight: %w", err)
		}
		if _, err := fmt.Fprintln(out, string(raw)); err != nil {
			return err
		}
	} else {
		tools := strings.Join(r.LocalTools, ", ")
		if tools == "" {
			tools = "none detected (mock available)"
		}
		if _, err := fmt.Fprintf(out, "Web UI embedded: %t\nGit on PATH: %t\nNode sandbox on PATH (%s): %t\nLocal AI tools (discovery only): %s\n", r.WebUI, r.Git, r.Sandbox, r.SandboxFound, tools); err != nil {
			return err
		}
	}
	if !r.WebUI {
		return errors.New(r.Next)
	}
	if !asJSON {
		_, err = fmt.Fprintln(out, r.Next)
	}
	return err
}
