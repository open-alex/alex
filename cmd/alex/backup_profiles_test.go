package main

import (
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func TestHubBackupCarriesTheProfilesAndTheirVersions(t *testing.T) {
	ctx := t.Context()
	src, dst := appConfig{Home: t.TempDir()}, appConfig{Home: t.TempDir()}
	st, err := store.Open(ctx, src.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProfile(ctx, store.ProfileSave{ProfileContent: domain.ProfileContent{Name: "支付答疑", Solves: "接口", Style: "先说结论",
		Tools: []domain.ProfileTool{{Service: "logs", Tool: "search", Digest: "d1"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.SaveProfile(ctx, p.ID, store.ProfileSave{ProfileContent: domain.ProfileContent{Name: "支付答疑", Solves: "也管对账"}, Base: 1}); err != nil {
		t.Fatal(err)
	}
	if err = st.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(t.TempDir(), "backup.zip")
	if err = runHubCmd(ctx, src, []string{"backup", "--out", snapshot}); err != nil {
		t.Fatal(err)
	}
	if err = runHubCmd(ctx, dst, []string{"restore", "--from", snapshot}); err != nil {
		t.Fatal(err)
	}
	back, err := store.Open(ctx, dst.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = back.Close() }()
	got, err := back.ReturnProfile(ctx, p.ID, 2, 1)
	if err != nil || got.Solves != "接口" || got.Style != "先说结论" || len(got.Tools) != 1 || got.Tools[0].Digest != "d1" {
		t.Fatalf("on the other machine: %+v %v", got, err)
	}
}
