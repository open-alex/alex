package hostinfo

import (
	"crypto/sha256"
	"fmt"
	"os"
	"runtime"
	"testing"
)

func TestImageDigestDoesNotReopenReplacedPath(t *testing.T) {
	t.Parallel()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	for name, data := range map[string]string{"image": "running", "replacement": "next"} {
		if err := root.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	original, err := root.Open("image")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Rename("replacement", "image"); err != nil {
		t.Fatal(err)
	}
	if got := imageDigest(original); got != fmt.Sprintf("%x", sha256.Sum256([]byte("running"))) {
		t.Fatal("hashed replacement")
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" && Process().Digest != "" {
		t.Fatal("unbound pathname was used as process proof")
	}
}
