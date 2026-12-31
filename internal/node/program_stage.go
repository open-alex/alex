package node

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/coder/websocket"
	"github.com/klauspost/compress/zstd"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/version"
)

// The one retained prefix is an anonymous file owned by the daemon's
// reader, never a path supplied by the peer. A disconnect revokes permission
// to append. Cancellation, a different offer or process exit frees the file.
type programStage struct {
	offer      protocol.StageProgram
	data, base *os.File
	offset     int64
	active     bool
}

func (s *programStage) detach() {
	s.active = false
	if s.base != nil {
		_ = s.base.Close()
		s.base = nil
	}
}

func (s *programStage) discard() {
	s.detach()
	if s.data != nil {
		_ = s.data.Close()
	}
	*s = programStage{}
}

var errNeedFull = errors.New("need full program")

func matchesDigest(f *os.File, want string) bool {
	hash := sha256.New()
	n, err := io.Copy(hash, io.NewSectionReader(f, 0, protocol.MaxProgramSize+1))
	return err == nil && n <= protocol.MaxProgramSize && hex.EncodeToString(hash.Sum(nil)) == want
}

func (s *programStage) begin(exe string, offer protocol.StageProgram, from version.Info) error {
	s.detach()
	if offer.Size <= 0 || offer.Size > protocol.MaxProgramSize || len(offer.SHA256) != 64 {
		return errors.New("invalid stream")
	}
	if err := validateProgram(protocol.DeviceUpdate{Target: offer.Target, FromCommit: offer.FromCommit}, from); err != nil {
		return err
	}
	if s.offer != offer {
		s.discard()
	}
	if offer.Base != "" {
		f, err := version.OpenProgram(exe)
		if err != nil {
			return err
		}
		s.base = f
		if !matchesDigest(f, offer.Base) {
			return errNeedFull
		}
	}
	if s.data == nil {
		f, err := os.CreateTemp(filepath.Dir(exe), ".alex-stream-*")
		if err != nil {
			return err
		}
		if err = os.Remove(f.Name()); err != nil {
			_ = f.Close()
			return err
		}
		s.offer, s.data = offer, f
	}
	s.active = true
	return nil
}

func (s *programStage) append(offset int64, block []byte) error {
	if !s.active || offset != s.offset || len(block) == 0 || len(block) > protocol.UpdateBlockSize || int64(len(block)) > s.offer.Size-offset {
		return errors.New("invalid stream offset")
	}
	n, err := s.data.Write(block)
	s.offset += int64(n)
	return err
}

// A delta is zstd over records of [little-endian base offset, byte
// differences]. The last record can be short. A sentinel means literal.
// Bound both work and output by the independently checked target length.
func (s *programStage) unpack(exe string, p *programTransfer, from version.Info) error {
	if !s.active || s.offset != s.offer.Size || !matchesDigest(s.data, s.offer.SHA256) {
		return errors.New("bad stream digest")
	}
	dec, err := zstd.NewReader(io.NewSectionReader(s.data, 0, s.offset), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(16<<20))
	if err != nil {
		return err
	}
	defer dec.Close()
	q := protocol.DeviceUpdate{Target: s.offer.Target, FromCommit: s.offer.FromCommit}
	hash := sha256.New()
	buf := make([]byte, 256<<10)
	var prior [protocol.DeltaBlock]byte
	for q.Offset < q.Target.SizeBytes {
		q.Block = buf[:min(int64(len(buf)), q.Target.SizeBytes-q.Offset)]
		if s.base == nil {
			if _, err = io.ReadFull(dec, q.Block); err != nil {
				return err
			}
		} else {
			for b := q.Block; len(b) > 0; {
				var header [4]byte
				if _, err = io.ReadFull(dec, header[:]); err != nil {
					return errNeedFull
				}
				off := binary.LittleEndian.Uint32(header[:])
				n := min(len(b), len(prior))
				if _, err = io.ReadFull(dec, b[:n]); err != nil {
					return errNeedFull
				}
				if off != ^uint32(0) {
					if _, err = s.base.ReadAt(prior[:n], int64(off)); err != nil {
						return errNeedFull
					}
					for i := range n {
						b[i] += prior[i]
					}
				}
				b = b[n:]
			}
		}
		_, _ = hash.Write(q.Block)
		if err = p.receive(exe, q, from); err != nil {
			return err
		}
		q.Offset += int64(len(q.Block))
	}
	if _, err = io.ReadFull(dec, buf[:1]); err != io.EOF || hex.EncodeToString(hash.Sum(nil)) != q.Target.SHA256 {
		if s.base != nil {
			return errNeedFull
		}
		return errors.New("bad decoded program")
	}
	return nil // still requires the normal commit, including build and file checks
}

func (d *Daemon) stageProgram(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage, data []byte) error {
	s := &d.stage
	var offset int64
	var block []byte
	offer := s.offer
	exe, err := os.Executable()
	begin := msg.Method == protocol.MethodStageProgram
	if begin {
		offer = protocol.StageProgram{}
		if json.Unmarshal(msg.Params, &offer) != nil {
			err = errors.New("invalid offer")
		}
	} else {
		msg.ID, offset, block = protocol.ReadProgramFrame(data)
	}
	if msg.ID == "" {
		s.discard()
		d.update.discard()
		return nil
	}
	if offer.Interrupt {
		d.jobs.settle(ctx)
	}
	d.mu.Lock()
	switch {
	case err != nil:
	case d.updatePlatform(version.Current()) == "" || d.conn != c || d.nodeID == "":
		err = errors.New("updates disabled")
	default:
		err = d.mayEnd(offer.Interrupt)
	}
	d.mu.Unlock()
	// Only this reader accepts dispatches. The final empty frame checks
	// idleness again under d.mu. Do not block heartbeat writes during I/O.
	if err == nil {
		if begin {
			d.update.discard()
			err = s.begin(exe, offer, version.Current())
		} else if err = s.append(offset, block); err == nil && s.offset == offer.Size {
			err = s.unpack(exe, &d.update, version.Current())
			s.discard()
		}
	}
	if err != nil {
		s.discard()
		d.update.discard()
		code := whyNotEnd(err)
		if errors.Is(err, errNeedFull) {
			code = protocol.CodeNeedFull
		}
		if code != 0 {
			return d.writeWire(ctx, c, protocol.WireMessage{ID: msg.ID, Error: wireError(code, err)})
		}
		return d.report(ctx, c, msg.ID, rejectedUpdate(err))
	}
	if begin {
		reply, _ := json.Marshal(protocol.StageReply{OK: true, Offset: s.offset})
		return d.writeWire(ctx, c, protocol.WireMessage{ID: msg.ID, Result: reply})
	}
	return d.report(ctx, c, msg.ID, nil)
}
