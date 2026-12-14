// Package fsroot manages the single $ALEX_HOME directory layout with kernel-enforced
// os.Root path containment, atomic file writes, and single-instance flock guards.
package fsroot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"uuid"

	"golang.org/x/sys/unix"
)

const (
	dirPermPrivate  = 0o700
	dirPermWork     = 0o750
	filePermPrivate = 0o600

	// DefaultHubID is used when --hub-id is not specified.
	DefaultHubID = "default"
	// DefaultNodeID is used when --node-id is not specified.
	DefaultNodeID = "default"
)

// ErrInstanceLocked indicates another Hub or Node process already holds the instance lock.
var ErrInstanceLocked = errors.New("instance lock already held")

// ErrPayloadTooLarge indicates an artifact stream exceeded its configured hard byte cap.
var ErrPayloadTooLarge = errors.New("payload exceeds maximum size")

// Home represents the unified $ALEX_HOME root (default ~/.alex).
type Home struct {
	Path string
}

// ResolveHome determines $ALEX_HOME from explicit override, env var, or ~/.alex.
func ResolveHome(override string) (Home, error) {
	p := strings.TrimSpace(override)
	if p == "" {
		p = strings.TrimSpace(os.Getenv("ALEX_HOME"))
	}
	if p == "" {
		homeDir, err := os.UserHomeDir()
		if err != nil {
			return Home{}, fmt.Errorf("fsroot.resolve_home: %w", err)
		}
		p = filepath.Join(homeDir, ".alex")
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return Home{}, fmt.Errorf("fsroot.abs(%s): %w", p, err)
	}
	if err := os.MkdirAll(abs, dirPermPrivate); err != nil {
		return Home{}, fmt.Errorf("fsroot.mkdir(%s): %w", abs, err)
	}
	return Home{Path: abs}, nil
}

// ValidateSegment rejects path separators and traversal segments in IDs.
func ValidateSegment(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("invalid path segment %q", name)
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return fmt.Errorf("invalid path segment %q", name)
	}
	return nil
}

// HubRoot holds an os.Root handle and instance lock for $ALEX_HOME/hubs/<hub_id>.
type HubRoot struct {
	Home     Home
	HubID    string
	BasePath string
	Root     *os.Root
	lockFile *os.File
}

// OpenHub initializes the Hub directory tree, acquires the single-instance lock, and opens os.Root.
func (h Home) OpenHub(hubID string, acquireLock bool) (*HubRoot, error) {
	if hubID == "" {
		hubID = DefaultHubID
	}
	if err := ValidateSegment(hubID); err != nil {
		return nil, fmt.Errorf("fsroot.open_hub: %w", err)
	}
	base := filepath.Join(h.Path, "hubs", hubID)
	dirs := []string{
		base,
		filepath.Join(base, "db", "backups"),
		filepath.Join(base, "cache"),
		filepath.Join(base, "brain", "shared", "skills"),
		filepath.Join(base, "blobs", "transcripts"),
		filepath.Join(base, "blobs", "artifacts"),
		filepath.Join(base, "blobs", "published"),
		filepath.Join(base, "vault"),
		filepath.Join(base, "runtime", "tmp"),
		filepath.Join(base, "logs"),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, dirPermPrivate); err != nil {
			return nil, fmt.Errorf("fsroot.open_hub.mkdir(%s): %w", d, err)
		}
	}

	var lockF *os.File
	if acquireLock {
		var err error
		lockF, err = acquireFlock(filepath.Join(base, "runtime", "hub.lock"))
		if err != nil {
			return nil, fmt.Errorf("fsroot.open_hub(%s): %w", hubID, err)
		}
	}

	root, err := os.OpenRoot(base)
	if err != nil {
		var unlockErr error
		if lockF != nil {
			unlockErr = releaseFlock(lockF)
		}
		return nil, fmt.Errorf("fsroot.open_hub.open_root(%s): %w", base, errors.Join(err, unlockErr))
	}

	return &HubRoot{
		Home:     h,
		HubID:    hubID,
		BasePath: base,
		Root:     root,
		lockFile: lockF,
	}, nil
}

// DBPath returns the SQLite database path for this Hub instance.
func (r *HubRoot) DBPath() string {
	return filepath.Join(r.BasePath, "db", "alex.db")
}

// SAG2DBPath returns the rebuildable derived SAG2 FTS5 index database path under hubs/<hub_id>/cache/.
// Kept strictly outside db/ so indexing never contends with operational SQLite writes and is excluded from backups.
func (r *HubRoot) SAG2DBPath() string {
	return filepath.Join(r.BasePath, "cache", "sag2.db")
}

// WriteAtomic writes data into a sibling temporary file inside runtime/tmp, fsyncs it,
// and atomically renames it into relPath inside the os.Root boundary.
func (r *HubRoot) WriteAtomic(relPath string, data []byte, perm os.FileMode) error {
	return writeAtomicInRoot(r.Root, r.BasePath, relPath, data, perm)
}

// WriteArtifact streams up to maxBytes into blobs/artifacts/YYYY/MM/<id> atomically inside os.Root,
// returning its clean slash-separated relative path, lowercase SHA-256 hex digest, and byte count.
func (r *HubRoot) WriteArtifact(id string, createdAt time.Time, src io.Reader, maxBytes int64) (string, string, int64, error) {
	if err := ValidateSegment(id); err != nil {
		return "", "", 0, fmt.Errorf("fsroot.write_artifact: %w", err)
	}
	if maxBytes <= 0 {
		return "", "", 0, fmt.Errorf("fsroot.write_artifact: maxBytes must be positive")
	}
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	} else {
		createdAt = createdAt.UTC()
	}
	relSlash := path.Join("blobs", "artifacts", createdAt.Format("2006"), createdAt.Format("01"), id)
	relOS := filepath.FromSlash(relSlash)
	parent := filepath.Dir(relOS)
	if err := r.Root.MkdirAll(parent, dirPermPrivate); err != nil {
		return "", "", 0, fmt.Errorf("fsroot.write_artifact.mkdir: %w", err)
	}
	tmpRel := filepath.Join("runtime", "tmp", uuid.NewV7().String()+".art")
	f, err := r.Root.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, filePermPrivate)
	if err != nil {
		return "", "", 0, fmt.Errorf("fsroot.write_artifact.create_tmp: %w", err)
	}
	tmpFull := filepath.Join(r.BasePath, tmpRel)
	cleanup := func() error {
		if rmErr := os.Remove(tmpFull); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return rmErr
		}
		return nil
	}
	hasher := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(src, maxBytes+1))
	if err != nil {
		return "", "", 0, fmt.Errorf("fsroot.write_artifact.copy: %w", errors.Join(err, f.Close(), cleanup()))
	}
	if n > maxBytes {
		return "", "", n, fmt.Errorf("fsroot.write_artifact: payload exceeds %d bytes: %w", maxBytes, errors.Join(ErrPayloadTooLarge, f.Close(), cleanup()))
	}
	if err := f.Sync(); err != nil {
		return "", "", 0, fmt.Errorf("fsroot.write_artifact.sync: %w", errors.Join(err, f.Close(), cleanup()))
	}
	if err := f.Close(); err != nil {
		return "", "", 0, fmt.Errorf("fsroot.write_artifact.close: %w", errors.Join(err, cleanup()))
	}
	if err := r.Root.Rename(tmpRel, relOS); err != nil {
		return "", "", 0, fmt.Errorf("fsroot.write_artifact.rename: %w", errors.Join(err, cleanup()))
	}
	return relSlash, hex.EncodeToString(hasher.Sum(nil)), n, nil
}

// ReadArtifact reads a stored artifact blob under blobs/artifacts/ bounded by maxBytes.
func (r *HubRoot) ReadArtifact(relPath string, maxBytes int64) ([]byte, error) {
	if relPath == "" || strings.HasPrefix(relPath, "/") || strings.Contains(relPath, `\`) {
		return nil, fmt.Errorf("fsroot.read_artifact: invalid relative path %q", relPath)
	}
	cleanSlash := path.Clean(relPath)
	if !strings.HasPrefix(cleanSlash, "blobs/artifacts/") || cleanSlash == "blobs/artifacts" {
		return nil, fmt.Errorf("fsroot.read_artifact: path outside blobs/artifacts: %q", relPath)
	}
	f, err := r.Root.Open(filepath.FromSlash(cleanSlash))
	if err != nil {
		return nil, fmt.Errorf("fsroot.read_artifact.open: %w", err)
	}
	defer func() { _ = f.Close() }() //nolint:errcheck // best-effort close of read-only artifact blob
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("fsroot.read_artifact.read: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("fsroot.read_artifact: blob exceeds %d bytes: %w", maxBytes, ErrPayloadTooLarge)
	}
	return data, nil
}

// OpenArtifact opens a stored artifact blob read-only inside the Hub os.Root boundary for streaming
// delivery (supporting HTTP Range requests without buffering large media payloads into RAM).
func (r *HubRoot) OpenArtifact(relPath string) (*os.File, os.FileInfo, error) {
	cleanSlash, err := validateArtifactRelPath(relPath)
	if err != nil {
		return nil, nil, err
	}
	f, err := r.Root.Open(filepath.FromSlash(cleanSlash))
	if err != nil {
		return nil, nil, fmt.Errorf("fsroot.open_artifact: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		return nil, nil, fmt.Errorf("fsroot.open_artifact.stat: %w", errors.Join(err, f.Close()))
	}
	return f, info, nil
}

// RemoveArtifact removes a stored artifact blob under blobs/artifacts/ (ignoring os.ErrNotExist).
func (r *HubRoot) RemoveArtifact(relPath string) error {
	cleanSlash, err := validateArtifactRelPath(relPath)
	if err != nil {
		return err
	}
	if rmErr := r.Root.Remove(filepath.FromSlash(cleanSlash)); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		return fmt.Errorf("fsroot.remove_artifact: %w", rmErr)
	}
	return nil
}

func validateArtifactRelPath(relPath string) (string, error) {
	if relPath == "" || strings.HasPrefix(relPath, "/") || strings.Contains(relPath, `\`) {
		return "", fmt.Errorf("fsroot.artifact_path: invalid relative path %q", relPath)
	}
	cleanSlash := path.Clean(relPath)
	if !strings.HasPrefix(cleanSlash, "blobs/artifacts/") || cleanSlash == "blobs/artifacts" {
		return "", fmt.Errorf("fsroot.artifact_path: path outside blobs/artifacts: %q", relPath)
	}
	return cleanSlash, nil
}

// Close releases the os.Root handle and any acquired instance lock.
func (r *HubRoot) Close() error {
	var errs []error
	if r.Root != nil {
		if err := r.Root.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if r.lockFile != nil {
		if err := releaseFlock(r.lockFile); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// NodeRoot holds an os.Root handle and instance lock for $ALEX_HOME/nodes/<node_id>.
type NodeRoot struct {
	Home     Home
	NodeID   string
	BasePath string
	Root     *os.Root
	lockFile *os.File
}

// OpenNode initializes the Node directory tree, acquires the single-instance lock, and opens os.Root.
func (h Home) OpenNode(nodeID string, acquireLock bool) (*NodeRoot, error) {
	if nodeID == "" {
		nodeID = DefaultNodeID
	}
	if err := ValidateSegment(nodeID); err != nil {
		return nil, fmt.Errorf("fsroot.open_node: %w", err)
	}
	base := filepath.Join(h.Path, "nodes", nodeID)
	dirs := []string{
		base,
		filepath.Join(base, "hubs"),
		filepath.Join(base, "runtime", "tmp"),
		filepath.Join(base, "logs"),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, dirPermPrivate); err != nil {
			return nil, fmt.Errorf("fsroot.open_node.mkdir(%s): %w", d, err)
		}
	}

	var lockF *os.File
	if acquireLock {
		var err error
		lockF, err = acquireFlock(filepath.Join(base, "runtime", "node.lock"))
		if err != nil {
			return nil, fmt.Errorf("fsroot.open_node(%s): %w", nodeID, err)
		}
	}

	root, err := os.OpenRoot(base)
	if err != nil {
		var unlockErr error
		if lockF != nil {
			unlockErr = releaseFlock(lockF)
		}
		return nil, fmt.Errorf("fsroot.open_node.open_root(%s): %w", base, errors.Join(err, unlockErr))
	}

	return &NodeRoot{
		Home:     h,
		NodeID:   nodeID,
		BasePath: base,
		Root:     root,
		lockFile: lockF,
	}, nil
}

// NodeHubScope represents the per-Hub isolated subtree under a Node.
type NodeHubScope struct {
	HubRef         string
	BasePath       string
	CredsPath      string
	JournalDBPath  string
	WorkspacesPath string
	ReposPath      string
	PrincipalsPath string
	ToolchainCache string
}

// EnsureHubScope creates the per-Hub isolated directories under nodes/<node_id>/hubs/<hub_ref>.
func (n *NodeRoot) EnsureHubScope(hubRef string) (NodeHubScope, error) {
	if err := ValidateSegment(hubRef); err != nil {
		return NodeHubScope{}, fmt.Errorf("fsroot.ensure_hub_scope: %w", err)
	}
	base := filepath.Join(n.BasePath, "hubs", hubRef)
	scope := NodeHubScope{
		HubRef:         hubRef,
		BasePath:       base,
		CredsPath:      filepath.Join(base, "creds"),
		JournalDBPath:  filepath.Join(base, "journal", "journal.db"),
		WorkspacesPath: filepath.Join(base, "workspaces"),
		ReposPath:      filepath.Join(base, "repos"),
		PrincipalsPath: filepath.Join(base, "principals"),
		ToolchainCache: filepath.Join(n.Home.Path, "cache", "toolchains", hubRef),
	}
	privateDirs := []string{
		scope.CredsPath,
		filepath.Dir(scope.JournalDBPath),
		scope.PrincipalsPath,
	}
	for _, d := range privateDirs {
		if err := os.MkdirAll(d, dirPermPrivate); err != nil {
			return NodeHubScope{}, fmt.Errorf("fsroot.ensure_hub_scope.mkdir(%s): %w", d, err)
		}
	}
	workDirs := []string{
		scope.WorkspacesPath,
		scope.ReposPath,
		scope.ToolchainCache,
	}
	for _, d := range workDirs {
		if err := os.MkdirAll(d, dirPermWork); err != nil {
			return NodeHubScope{}, fmt.Errorf("fsroot.ensure_hub_scope.mkdir(%s): %w", d, err)
		}
	}
	return scope, nil
}

// WriteAtomic atomically writes a file within the Node's os.Root boundary.
func (n *NodeRoot) WriteAtomic(relPath string, data []byte, perm os.FileMode) error {
	return writeAtomicInRoot(n.Root, n.BasePath, relPath, data, perm)
}

// Close releases the os.Root handle and any acquired instance lock.
func (n *NodeRoot) Close() error {
	var errs []error
	if n.Root != nil {
		if err := n.Root.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if n.lockFile != nil {
		if err := releaseFlock(n.lockFile); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func writeAtomicInRoot(root *os.Root, basePath, relPath string, data []byte, perm os.FileMode) error {
	if relPath == "" || filepath.IsAbs(relPath) {
		return fmt.Errorf("fsroot.write_atomic: relative path required, got %q", relPath)
	}
	clean := filepath.Clean(relPath)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("fsroot.write_atomic: path escapes root: %q", relPath)
	}
	parent := filepath.Dir(clean)
	if parent != "." {
		if err := root.MkdirAll(parent, dirPermPrivate); err != nil {
			return fmt.Errorf("fsroot.write_atomic.mkdir(%s): %w", parent, err)
		}
	}

	tmpRel := filepath.Join("runtime", "tmp", uuid.NewV7().String()+".tmp")
	f, err := root.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return fmt.Errorf("fsroot.write_atomic.create_tmp: %w", err)
	}
	tmpFull := filepath.Join(basePath, tmpRel)
	cleanup := func() error {
		if rmErr := os.Remove(tmpFull); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return rmErr
		}
		return nil
	}

	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("fsroot.write_atomic.write: %w", errors.Join(err, f.Close(), cleanup()))
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("fsroot.write_atomic.sync: %w", errors.Join(err, f.Close(), cleanup()))
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("fsroot.write_atomic.close: %w", errors.Join(err, cleanup()))
	}

	// Verify destination cannot escape os.Root before atomic rename.
	if parent != "." {
		if _, err := root.Stat(parent); err != nil {
			return fmt.Errorf("fsroot.write_atomic.verify_parent: %w", errors.Join(err, cleanup()))
		}
	}
	if err := root.Rename(tmpRel, clean); err != nil {
		return fmt.Errorf("fsroot.write_atomic.rename(%s): %w", clean, errors.Join(err, cleanup()))
	}
	return nil
}

func acquireFlock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, filePermPrivate)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		closeErr := f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, errors.Join(ErrInstanceLocked, closeErr)
		}
		return nil, errors.Join(err, closeErr)
	}
	return f, nil
}

func releaseFlock(f *os.File) error {
	unlockErr := unix.Flock(int(f.Fd()), unix.LOCK_UN)
	closeErr := f.Close()
	return errors.Join(unlockErr, closeErr)
}

// AcquireBlockingFlock acquires an exclusive blocking advisory lock at path, creating parent dirs if needed.
func AcquireBlockingFlock(lockPath string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), dirPermWork); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, filePermPrivate)
	if err != nil {
		return nil, err
	}
	for {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX)
		if err == nil {
			return f, nil
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return nil, errors.Join(err, f.Close())
	}
}

// AcquireFlockContext acquires an exclusive advisory lock at lockPath, polling non-blockingly
// so context cancellation or deadlines abort immediately instead of hanging indefinitely.
func AcquireFlockContext(ctx context.Context, lockPath string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), dirPermWork); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, filePermPrivate)
	if err != nil {
		return nil, err
	}
	delay := 15 * time.Millisecond
	const maxDelay = 100 * time.Millisecond
	for {
		lockErr := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if lockErr == nil {
			return f, nil
		}
		if !errors.Is(lockErr, unix.EWOULDBLOCK) && !errors.Is(lockErr, unix.EAGAIN) && !errors.Is(lockErr, unix.EINTR) {
			return nil, errors.Join(lockErr, f.Close())
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, errors.Join(ctx.Err(), f.Close())
		case <-timer.C:
		}
		delay = min(delay*2, maxDelay)
	}
}

// ReleaseFlock unlocks and closes a file obtained from AcquireBlockingFlock.
func ReleaseFlock(f *os.File) error {
	if f == nil {
		return nil
	}
	return releaseFlock(f)
}
