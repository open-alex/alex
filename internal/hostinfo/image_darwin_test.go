//go:build darwin && cgo

package hostinfo

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestDarwinImageBinding(t *testing.T) {
	t.Parallel()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	src, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := src.Close(); err != nil {
			t.Error(err)
		}
	}()
	original, err := src.Open(filepath.Base(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := original.Close(); err != nil {
			t.Error(err)
		}
	}()
	other, err := root.OpenFile("identical", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(sum, other), original)
	if err := other.Close(); err != nil || copyErr != nil {
		t.Fatal(err, copyErr)
	}
	want := fmt.Sprintf("%x", sum.Sum(nil))
	if candidateDigest(filepath.Join(dir, "identical")) != "" || candidateDigest(filepath.Join(dir, "missing")) != "" {
		t.Fatal("unbound candidate")
	}
	a := Process()
	if a != Process() {
		t.Fatal("unstable process identity")
	}
	if a.Digest == "" {
		if processDigest() != "" {
			t.Fatal("unexpected unbound cache")
		}
		t.Log("kernel image proof unavailable; digest unknown")
		return
	}
	if a.Digest != want || candidateDigest(path) != want {
		t.Fatal("full executable digest mismatch")
	}
	t.Log("matched kernel object and independent SHA-256")
}
