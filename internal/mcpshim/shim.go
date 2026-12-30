package mcpshim

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net"
	"slices"
	"sync"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/version"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ServeStdio runs the lightweight stateless MCP stdio <-> Node UDS bridge.
// Verified against Claude Code 2.1.346 & Codex 0.178.0:
// - Ignores JSON-RPC notifications without an "id" (e.g., notifications/initialized).
// - Handles "server/discover" with {} result before "initialize".
//   - Serves deterministic sorted RegisteredMCPTools on "tools/list", or with ask
//     only the one that asks the owner, or only those named, or with desk also DeskTools.
func ServeStdio(ctx context.Context, r io.Reader, w io.Writer, sockPath string, sessionID domain.SessionID, ask, desk bool, only ...string) error {
	return serve(ctx, r, w, sockPath, sessionID, ask, desk, nil, only...)
}

func serve(ctx context.Context, r io.Reader, w io.Writer, sockPath string, sessionID domain.SessionID, ask, desk bool, ext *external, only ...string) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var wmu sync.Mutex
	writeResp := func(resp rpcResponse) error {
		resp.JSONRPC = "2.0"
		b, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		wmu.Lock()
		defer wmu.Unlock()
		_, err = w.Write(append(b, '\n'))
		return err
	}

	tools := protocol.RegisteredMCPTools()
	if ask {
		tools = protocol.AskOwnerTools()
	} else if len(only) > 0 {
		tools = slices.DeleteFunc(append(tools, protocol.HistoryTools()...), func(t protocol.ToolPolicy) bool { return !slices.Contains(only, t.Name) })
	} else if desk {
		tools = append(tools, protocol.DeskTools()...)
		slices.SortFunc(tools, func(a, b protocol.ToolPolicy) int { return cmp.Compare(a.Name, b.Name) })
	}
	var offered any = tools
	init := map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]any{"name": "alex-mcp-shim", "version": version.Version},
	}
	invoke := callTool
	if ext != nil {
		offered, invoke = ext.tools, ext.invoke
		init["serverInfo"] = map[string]any{"name": "alex_ext", "version": version.Version}
		init["instructions"] = ext.instructions
	}
	for sc.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		// Notifications have no ID; do not send a JSON-RPC response.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}

		switch req.Method {
		case "server/discover":
			if err := writeResp(rpcResponse{ID: req.ID, Result: map[string]any{}}); err != nil {
				return err
			}
		case "initialize":
			if err := writeResp(rpcResponse{
				ID:     req.ID,
				Result: init,
			}); err != nil {
				return err
			}
		case "tools/list":
			if err := writeResp(rpcResponse{
				ID:     req.ID,
				Result: map[string]any{"tools": offered},
			}); err != nil {
				return err
			}
		case "tools/call":
			var params struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if err := json.Unmarshal(req.Params, &params); err != nil {
				_ = writeResp(rpcResponse{ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid tools/call params"}})
				continue
			}
			call := func() {
				_ = writeResp(rpcResponse{ID: req.ID, Result: invoke(sockPath, protocol.MCPProxyRequest{
					SessionID: sessionID,
					ToolName:  params.Name,
					Arguments: params.Arguments,
				})})
			}
			if ask {
				// The owner may take hours. This program still has to end once
				// Claude closes the pipe, so the loop keeps reading.
				go call()
			} else {
				call()
			}
		default:
			_ = writeResp(rpcResponse{ID: req.ID, Result: map[string]any{}})
		}
	}
	return sc.Err()
}

func callTool(sockPath string, req protocol.MCPProxyRequest) map[string]any {
	proxyResp, err := callUDS(sockPath, req)
	if err != nil {
		return mcpTextResult(true, "UDS_BRIDGE_ERROR: "+err.Error())
	}
	if !proxyResp.Allowed {
		denyPayload := map[string]any{
			"error":  "ALEX_POLICY_DENIED",
			"reason": proxyResp.Reason,
		}
		if len(proxyResp.Result) > 0 {
			var detail any
			if err := json.Unmarshal(proxyResp.Result, &detail); err == nil {
				denyPayload["detail"] = detail
			} else {
				denyPayload["detail"] = string(proxyResp.Result)
			}
		}
		b, _ := json.Marshal(denyPayload)
		return mcpTextResult(true, string(b))
	}
	var text string // as it is, not as a line of JSON
	if json.Unmarshal(proxyResp.Result, &text) == nil {
		return mcpTextResult(false, text)
	}
	return mcpTextResult(false, string(proxyResp.Result))
}

func mcpTextResult(isErr bool, text string) map[string]any {
	return map[string]any{
		"isError": isErr,
		"content": []map[string]any{
			{"type": "text", "text": text},
		},
	}
}

func callUDS(sockPath string, req protocol.MCPProxyRequest) (protocol.MCPProxyResponse, error) {
	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		return protocol.MCPProxyResponse{}, err
	}
	defer func() { _ = conn.Close() }()
	b, err := json.Marshal(req)
	if err != nil {
		return protocol.MCPProxyResponse{}, err
	}
	if _, err := conn.Write(append(b, '\n')); err != nil {
		return protocol.MCPProxyResponse{}, err
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	if !sc.Scan() {
		if sc.Err() != nil {
			return protocol.MCPProxyResponse{}, sc.Err()
		}
		return protocol.MCPProxyResponse{}, io.EOF
	}
	var resp protocol.MCPProxyResponse
	if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
		return protocol.MCPProxyResponse{}, err
	}
	return resp, nil
}
