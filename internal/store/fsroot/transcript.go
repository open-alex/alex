package fsroot

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/open-alex/alex/internal/obs"
)

const (
	// MaxTranscriptReadBytes bounds HTTP/CLI transcript reads to avoid unbounded memory allocation.
	MaxTranscriptReadBytes int64 = 8 * 1024 * 1024
)

// AppendTranscript appends a single NDJSON line into blobs/transcripts/YYYY/MM/<run_id>.ndjson
// strictly inside the Hub's os.Root boundary (cold storage, never indexed into SQLite/FTS5).
func (r *HubRoot) AppendTranscript(runID string, occurredAt time.Time, line []byte) (string, error) {
	if r == nil || r.Root == nil {
		return "", fmt.Errorf("fsroot.append_transcript: hub root unavailable")
	}
	if err := ValidateSegment(runID); err != nil {
		return "", fmt.Errorf("fsroot.append_transcript: %w", err)
	}
	ts := occurredAt.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	relDir := filepath.Join("blobs", "transcripts", ts.Format("2006"), ts.Format("01"))
	if err := r.Root.MkdirAll(relDir, dirPermPrivate); err != nil {
		return "", fmt.Errorf("fsroot.append_transcript.mkdir(%s): %w", relDir, err)
	}
	relPath := filepath.Join(relDir, runID+".ndjson")
	f, err := r.Root.OpenFile(relPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, filePermPrivate)
	if err != nil {
		return "", fmt.Errorf("fsroot.append_transcript.open(%s): %w", relPath, err)
	}
	line = obs.RedactBytes(line)
	buf := make([]byte, 0, len(line)+1)
	buf = append(buf, line...)
	if len(line) == 0 || line[len(line)-1] != '\n' {
		buf = append(buf, '\n')
	}
	_, writeErr := f.Write(buf)
	closeErr := f.Close()
	if writeErr != nil {
		return "", fmt.Errorf("fsroot.append_transcript.write: %w", writeErr)
	}
	if closeErr != nil {
		return "", fmt.Errorf("fsroot.append_transcript.close: %w", closeErr)
	}
	return relPath, nil
}

// ReadTranscript reads up to maxBytes of a cold transcript file within os.Root.
func (r *HubRoot) ReadTranscript(relPath string, maxBytes int64) (_ []byte, retErr error) {
	if r == nil || r.Root == nil {
		return nil, fmt.Errorf("fsroot.read_transcript: hub root unavailable")
	}
	if maxBytes <= 0 || maxBytes > MaxTranscriptReadBytes {
		maxBytes = MaxTranscriptReadBytes
	}
	f, err := r.Root.Open(relPath)
	if err != nil {
		return nil, fmt.Errorf("fsroot.read_transcript.open(%s): %w", relPath, err)
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return nil, fmt.Errorf("fsroot.read_transcript.read(%s): %w", relPath, err)
	}
	return data, nil
}
