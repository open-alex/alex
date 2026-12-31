package history

import (
	"io"
	"os"
	"strings"

	"github.com/klauspost/compress/zstd"
)

const packed = ".zst"

// RecordName is the name of a session's record without its ending. Codex packs
// the records that it has not written to for about a week.
func RecordName(name string) (string, bool) {
	return strings.CutSuffix(strings.TrimSuffix(name, packed), ".jsonl")
}

// repeated tells whether this is the packed copy of a record that is still there.
func repeated(path string) bool {
	plain, ok := strings.CutSuffix(path, packed)
	if !ok {
		return false
	}
	_, err := os.Stat(plain)
	return err == nil
}

type unpacked struct {
	*zstd.Decoder
	file *os.File
}

func (u unpacked) Close() error {
	u.Decoder.Close()
	return u.file.Close()
}

// OpenRecord reads a session's record, packed or not, without holding all of it.
func OpenRecord(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil || !strings.HasSuffix(path, packed) {
		return f, err
	}
	rd, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(128<<20))
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return unpacked{rd, f}, nil
}
