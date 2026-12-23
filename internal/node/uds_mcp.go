package node

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"

	"github.com/open-alex/alex/internal/protocol"
)

type ProxyFunc func(ctx context.Context, req protocol.MCPProxyRequest) protocol.MCPProxyResponse

// UDSServer hosts the Node's short-path UNIX domain socket for `alex mcp-shim`.
type UDSServer struct {
	sockPath string
	ln       net.Listener
	proxyFn  ProxyFunc
	mu       sync.Mutex
	closed   bool
	cancel   context.CancelFunc
}

// ShortSocketPath respects a sandbox's private temporary directory. When
// the absolute socket name would exceed macOS sun_path, keep the short
// default. Never replace a denied private path with a different directory.
func ShortSocketPath(seed string) (string, error) {
	sum := sha256.Sum256([]byte(seed))
	name := hex.EncodeToString(sum[:4]) + ".sock"
	base := os.TempDir()
	dirname := fmt.Sprintf("alex-%d", os.Getuid())
	if !filepath.IsAbs(base) || len(filepath.Join(base, dirname, name)) >= 104 {
		base = "/tmp"
	}
	dir := filepath.Join(base, dirname)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

func StartUDSServer(ctx context.Context, sockPath string, proxyFn ProxyFunc) (*UDSServer, error) {
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, fmt.Errorf("listen uds %s: %w", sockPath, err)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &UDSServer{cancel: cancel, sockPath: sockPath, ln: ln, proxyFn: proxyFn}
	go s.serve(ctx)
	return s, nil
}

// Path is empty, and Close does nothing, while a turn has no socket yet.
func (s *UDSServer) Path() string {
	if s == nil {
		return ""
	}
	return s.sockPath
}

func (s *UDSServer) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	// net.UnixListener removes only its own socket on Close.
	return s.ln.Close()
}

func (s *UDSServer) serve(ctx context.Context) {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			s.mu.Lock()
			c := s.closed
			s.mu.Unlock()
			if c || ctx.Err() != nil {
				return
			}
			continue
		}
		go s.handleConn(ctx, conn)
	}
}

func (s *UDSServer) handleConn(ctx context.Context, conn net.Conn) {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	defer func() { _ = conn.Close() }()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var req protocol.MCPProxyRequest
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			resp, _ := json.Marshal(protocol.MCPProxyResponse{Allowed: false, Reason: "invalid UDS request json"})
			_, _ = conn.Write(append(resp, '\n'))
			continue
		}
		resp := s.proxyFn(ctx, req)
		b, _ := json.Marshal(resp)
		_, _ = conn.Write(append(b, '\n'))
	}
}
