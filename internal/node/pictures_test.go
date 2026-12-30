package node

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

// A picture is kept as it was looked at, for that session only. Nothing but pictures
// can be had this way.
func TestPicturesAreKeptAsTheyWereLookedAt(t *testing.T) {
	t.Parallel()
	d, _ := connectStandIn(t, t.Context(), hello+"\n"+result)
	work, png := t.TempDir(), "\x89PNG\r\n\x1a\nfirst"
	shot := filepath.Join(work, "shot.png")
	for path, content := range map[string]string{shot: png, filepath.Join(work, "key.png"): "secret"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	kept := d.keepPictures("ses_a", work, []protocol.Picture{{Path: "shot.png"}, {Path: "key.png"}, {Path: "gone.png"}, {Data: []byte("\xff\xd8\xff\xe0")}, {Data: []byte("text")}})
	if len(kept) != 2 || kept[0].Name != "shot.png" || kept[1].Name != "" {
		t.Fatalf("kept %+v", kept)
	}
	if err := os.WriteFile(shot, []byte("\x89PNG\r\n\x1a\nsecond"), 0o600); err != nil {
		t.Fatal(err)
	}
	get := func(id string) (string, error) {
		res, err := d.turnFile(t.Context(), protocol.TurnFileParams{SessionID: "ses_a", Path: protocol.PicturePath + id})
		return string(res.Data), err
	}
	if data, err := get(kept[0].ID); err != nil || data != png {
		t.Errorf("got %q, %v", data, err)
	}
	if _, err := d.turnFile(t.Context(), protocol.TurnFileParams{SessionID: "ses_b", Path: protocol.PicturePath + kept[0].ID}); err == nil {
		t.Error("another session got it")
	}
	for _, id := range []string{"../../node.json", "../ses_a/" + kept[0].ID, "", "x.png"} {
		if _, err := get(id); err == nil {
			t.Errorf("%q was handed out", id)
		}
	}
}
