package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/history"
)

func TestPortableHistoryIsReadOnly(t *testing.T) {
	ctx := t.Context()
	src, dst := appConfig{Home: t.TempDir()}, appConfig{Home: t.TempDir()}
	if err := runHubCmd(ctx, src, []string{"init"}); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "history.zip")
	empty := filepath.Join(t.TempDir(), "empty.zip")
	if err := runHubCmd(ctx, src, []string{"backup", "--out", empty}); err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	w, err := z.Create("index.json")
	if err != nil {
		t.Fatal(err)
	}
	demo := history.Archive{Format: "alex-history-v1", Threads: []history.Thread{{ID: "legacy", Title: "old thread", Turns: []history.Turn{{ID: "t", Seq: 1, User: "original", Assistant: "no re-execution"}}}}}
	if err = json.NewEncoder(w).Encode(demo); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(src.Home, history.Path)
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(src.Home, "owner-access.db"), []byte("private login"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = runHubCmd(ctx, src, []string{"backup", "--out", snap}); err != nil {
		t.Fatal(err)
	}
	if _, err = restoreHub(ctx, dst, snap); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dst.Home, "owner-access.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("login data travelled inside the bundle")
	}
	check := func(home string) {
		a, e := history.Load(filepath.Join(home, history.Path))
		if e != nil || a.Stats().Turns != 1 || a.Thread("legacy").Turns[0].User != "original" {
			t.Fatalf("lost transcript: %v", e)
		}
	}
	check(dst.Home)
	if err = os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	corrupt := filepath.Join(t.TempDir(), "bad.zip")
	if err = runHubCmd(ctx, src, []string{"backup", "--out", corrupt}); err != nil {
		t.Fatal(err)
	}
	if _, err = restoreHub(ctx, dst, corrupt); err == nil {
		t.Fatal("invalid history accepted")
	}
	check(dst.Home)
	rollback, err := restoreHub(ctx, dst, empty)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dst.Home, history.Path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("mixed a previous archive into another owner's workspace")
	}
	check(rollback)
}
