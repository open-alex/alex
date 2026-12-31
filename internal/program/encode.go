// Package program prepares a device update. The output is deterministic:
// the same release pair produces the same digest after a reconnect.
package program

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"

	"github.com/klauspost/compress/zstd"
	"github.com/open-alex/alex/internal/protocol"
)

// Encode compresses either the whole program or a sequence of 1 KiB
// differences. Subtraction leaves long runs of zeros even when a linker
// shifted a section and changed many addresses inside it.
func Encode(ctx context.Context, target, base []byte) ([]byte, error) {
	var dst bytes.Buffer
	level := zstd.SpeedBetterCompression
	if base != nil {
		// Spend more CPU on the mostly sparse differences, not on a full retry.
		level = zstd.SpeedBestCompression
	}
	enc, err := zstd.NewWriter(&dst, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(8<<20), zstd.WithEncoderLevel(level))
	if err != nil {
		return nil, err
	}
	if base == nil {
		for len(target) > 0 && ctx.Err() == nil {
			n := min(len(target), 256<<10)
			if _, err = enc.Write(target[:n]); err != nil {
				break
			}
			target = target[n:]
		}
	} else {
		err = delta(ctx, enc, target, base)
	}
	closeErr := enc.Close()
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return dst.Bytes(), closeErr
}

// Sample every 32 bytes of the old file. A collision only hurts the
// compression ratio: each record always carries every difference.
func delta(ctx context.Context, w io.Writer, target, base []byte) error {
	const bits = 22
	slot := func(b []byte) uint64 { return (binary.LittleEndian.Uint64(b) * 0x9e3779b97f4a7c15) >> (64 - bits) }
	index := make([]int32, 1<<bits)
	for i := 0; i+8 <= len(base); i += 32 {
		index[slot(base[i:])] = int32(i + 1)
	}
	var record [4 + protocol.DeltaBlock]byte
	prior := 0
	for len(target) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := min(len(target), protocol.DeltaBlock)
		b := target[:n]
		off, best := -1, 0
		try := func(pos int) {
			if pos < 0 || pos+n > len(base) {
				return
			}
			old := base[pos : pos+n]
			score := 0
			for i := 0; i < n; i += 13 {
				if b[i] == old[i] {
					score++
				}
			}
			if score > best {
				best, off = score, pos
			}
		}
		try(prior)
		if best*13 < n*9/10 {
			// Across several releases even the entire prefix may have changed.
			// A match later in the same block can still align its unchanged tail.
			for j := 0; j+8 <= n; j++ {
				at := int(index[slot(b[j:])]) - 1
				if at < j || at-j == off || binary.LittleEndian.Uint64(base[at:]) != binary.LittleEndian.Uint64(b[j:]) {
					continue
				}
				try(at - j)
				if best*13 >= n*9/10 {
					break
				}
			}
		}
		if best*13 < n/4 {
			off = -1
		}
		binary.LittleEndian.PutUint32(record[:], uint32(off))
		copy(record[4:], b)
		if off >= 0 {
			for i, v := range base[off : off+n] {
				record[4+i] -= v
			}
			prior = off + n
		} else {
			prior += n
		}
		if _, err := w.Write(record[:n+4]); err != nil {
			return err
		}
		target = target[n:]
	}
	return nil
}
