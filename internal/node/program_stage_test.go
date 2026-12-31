package node

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/program"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
	"github.com/open-alex/alex/internal/version"
)

func TestProgramStage(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "alex")
	old := bytes.Repeat([]byte("before"), 200)
	next := append(bytes.Clone(old), '!')
	next[15]++
	if err := testprog.WriteFile(exe, old, 0700); err != nil {
		t.Fatal(err)
	}
	digest := func(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
	from := version.Info{Version: "3.0.1", Commit: strings.Repeat("a", 40)}
	target := domain.BootstrapTarget{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Version: "3.0.2", Commit: strings.Repeat("b", 40), SizeBytes: int64(len(next)), SHA256: digest(next)}
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = enc.Close() }()
	for _, mode := range []string{"full", "delta", "bad base", "bad digest", "excess", "bad offset", "changed offer"} {
		t.Run(mode, func(t *testing.T) {
			var s programStage
			var p programTransfer
			defer s.discard()
			defer p.discard()
			q := protocol.StageProgram{Target: target, FromCommit: from.Commit}
			raw := next
			switch mode {
			case "delta", "bad offset":
				q.Base = digest(old)
				raw = binary.LittleEndian.AppendUint32(nil, 0)
				if mode == "bad offset" {
					raw[3] = 1
				}
				for i := range protocol.DeltaBlock {
					raw = append(raw, next[i]-old[i])
				}
				raw = binary.LittleEndian.AppendUint32(raw, ^uint32(0))
				raw = append(raw, next[protocol.DeltaBlock:]...)
			case "excess":
				raw = append(bytes.Clone(next), 1)
			case "bad base":
				q.Base = digest(next)
			}
			payload := enc.EncodeAll(raw, nil)
			q.Size, q.SHA256 = int64(len(payload)), digest(payload)
			if mode == "bad digest" {
				q.SHA256 = digest(old)
			}
			err := s.begin(exe, q, from)
			if mode == "bad base" {
				if !errors.Is(err, errNeedFull) {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			id, off, b := protocol.ReadProgramFrame(protocol.ProgramFrame("rpc", 0, payload[:5]))
			if id != "rpc" || s.append(off, b) != nil || s.append(off, b) == nil {
				t.Fatal("offset")
			}
			s.detach()
			if s.append(5, payload[5:]) == nil {
				t.Fatal("unnegotiated resume")
			}
			if mode == "changed offer" {
				q.SHA256 = digest(old)
			}
			if err = s.begin(exe, q, from); err != nil {
				t.Fatal(err)
			}
			if mode == "changed offer" {
				if s.offset != 0 {
					t.Fatal("stale prefix")
				}
				return
			}
			if s.offset != 5 || s.append(s.offset, payload[5:]) != nil {
				t.Fatal("resume")
			}
			err = s.unpack(exe, &p, from)
			if mode == "full" || mode == "delta" {
				if err != nil || !matchesDigest(p.file, target.SHA256) {
					t.Fatal(err)
				}
			} else if err == nil {
				t.Fatal("accepted damaged input")
			}
			if got, e := os.ReadFile(exe); e != nil || !bytes.Equal(got, old) {
				t.Fatal("installed without commit")
			}
		})
	}
}

// Use the actual Hub encoder with a shifted section, a short tail and a
// frame break inside a compressed record, with no network fetch available.
func TestProgramStageRoundTrip(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "alex")
	base := make([]byte, 2<<20)
	rng := rand.New(rand.NewPCG(12, 34))
	for i := range base {
		base[i] = byte(rng.Uint32())
	}
	if err := testprog.WriteFile(exe, base, 0700); err != nil {
		t.Fatal(err)
	}
	next := append([]byte("insert"), base...)
	for i := 0; i < len(next); i += 43 {
		next[i]++
	}
	from := version.Info{Version: "3.0.1", Commit: strings.Repeat("a", 40)}
	digest := func(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
	target := domain.BootstrapTarget{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Version: "3.0.2", Commit: strings.Repeat("b", 40), SizeBytes: int64(len(next)), SHA256: digest(next)}
	for _, old := range [][]byte{base, nil} {
		var s programStage
		var p programTransfer
		defer s.discard()
		defer p.discard()
		data, err := program.Encode(t.Context(), next, old)
		if err != nil {
			t.Fatal(err)
		}
		q := protocol.StageProgram{Target: target, FromCommit: from.Commit, Size: int64(len(data)), SHA256: digest(data)}
		if old != nil {
			q.Base = digest(old)
			if len(data) > len(next)/2 {
				t.Fatalf("shifted section did not match: %d", len(data))
			}
		}
		if err = s.begin(exe, q, from); err != nil {
			t.Fatal(err)
		}
		if err = s.append(0, data[:17]); err != nil {
			t.Fatal(err)
		}
		s.detach()
		again, err := program.Encode(t.Context(), next, old)
		if err != nil || !bytes.Equal(again, data) {
			t.Fatal("different content on retry")
		}
		if err = s.begin(exe, q, from); err != nil || s.offset != 17 {
			t.Fatal("not resumed", err)
		}
		for s.offset < q.Size {
			if err = s.append(s.offset, again[s.offset:min(q.Size, s.offset+256<<10)]); err != nil {
				t.Fatal(err)
			}
		}
		if err = s.unpack(exe, &p, from); err != nil || !matchesDigest(p.file, target.SHA256) {
			t.Fatal(err)
		}
	}
}
