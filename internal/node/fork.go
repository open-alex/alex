package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// bringFork puts the record of the session that a turn is forked from where its
// executor looks for it. On a device with a grant each session has a home of its own.
func (d *Daemon) bringFork(ctx context.Context, p protocol.DispatchCommandParams) error {
	switch p.Harness {
	case domain.HarnessFake:
		return nil
	case domain.HarnessCC, domain.HarnessCodex:
	default:
		return fmt.Errorf("%s cannot fork a session", p.Harness)
	}
	if p.Fork.Ref == "" {
		return errors.New("nothing is known to fork")
	}
	ref, managed, _, err := lastTurn(ctx, d.cfg.NodeDir, p.Fork.Session)
	if err != nil {
		return err
	}
	if ref != p.Fork.Ref {
		return errors.New("the session has another record by now")
	}
	was, err := statesOf(d.cfg.NodeDir, p.Fork.Session, managed)
	if err != nil {
		return err
	}
	from, to := was[p.Harness], ""
	if p.SkillDigest != "" || len(p.Skills) > 0 {
		_, to, err = managedState(d.cfg.NodeDir, p.SessionID, p.SkillDigest, p.Harness)
	} else {
		to, err = natives[p.Harness].own()
	}
	if err != nil || from == "" {
		return errors.Join(err, errors.New("no record of it by this executor"))
	}
	record := ""
	eachRecord(filepath.Join(from, natives[p.Harness].records), ref, func(path string) bool {
		record = path
		return false
	})
	if record == "" {
		return errors.New("its record is gone")
	}
	if from == to {
		return nil
	}
	below, err := filepath.Rel(from, record)
	if err != nil {
		return err
	}
	return copyRecord(record, filepath.Join(to, below))
}

// copyRecord takes a record as it is now. The session it is of may be writing on.
func copyRecord(from, to string) (err error) {
	if err = os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Close())
}
