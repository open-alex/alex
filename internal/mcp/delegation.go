package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2aclient"
	"github.com/open-alex/alex/internal/domain"
)

// ReviewCard only parses an owner-supplied public card. No discovery,
// authentication, dynamic extensions or callback registration occurs.
func ReviewCard(raw string) (domain.ExternalAgent, error) {
	var card a2a.AgentCard
	var none domain.ExternalAgent
	if len(raw) > 64<<10 || json.Unmarshal([]byte(raw), &card) != nil {
		return none, domain.ErrInvalidInput
	}
	if card.ProtocolVersion != "0.3.0" || card.PreferredTransport != "" && card.PreferredTransport != a2a.TransportProtocolJSONRPC || len(card.Security) > 0 || len(card.SecuritySchemes) > 0 {
		return none, domain.ErrInvalidInput
	}
	if !slices.Contains(card.DefaultInputModes, "text/plain") || !slices.Contains(card.DefaultOutputModes, "text/plain") {
		return none, domain.ErrInvalidInput
	}
	name := strings.TrimSpace(card.Name)
	if name == "" || len(name) > 160 || card.Version == "" || len(card.Version) > 80 || !publicAgentEndpoint(card.URL) || len(card.Skills) == 0 || len(card.Skills) > 100 {
		return none, domain.ErrInvalidInput
	}
	skills := make([]string, 0, len(card.Skills))
	for _, skill := range card.Skills {
		if len(skill.Security) > 0 || strings.TrimSpace(skill.Name) == "" || len(skill.Name) > 180 {
			return none, domain.ErrInvalidInput
		}
		skills = append(skills, skill.Name)
	}
	return domain.ExternalAgent{Name: name, Endpoint: card.URL, Version: card.Version, Skills: skills}, nil
}

func publicAgentEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || len(endpoint) > 1024 || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || u.Host != u.Hostname() {
		return false
	}
	host := u.Hostname()
	if host == "" || !strings.Contains(host, ".") || strings.HasSuffix(host, ".") || net.ParseIP(host) != nil {
		return false
	}
	for _, ch := range host {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyz0123456789-.", ch) {
			return false
		}
	}
	return true
}

// Dial the address we checked. Do not inherit ambient proxies, cookies, or
// credentials, and never redirect a reviewed message to another recipient.
func dialAgent(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, domain.ErrForbidden
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
	if err != nil {
		return nil, err
	}
	for _, ip := range addresses {
		ip = ip.Unmap()
		if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() {
			continue
		}
		excluded := false
		for _, prefix := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "168.63.129.16/32"} {
			if netip.MustParsePrefix(prefix).Contains(ip) {
				excluded = true
				break
			}
		}
		if !excluded {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}
	}
	return nil, domain.ErrForbidden
}

type boundedAgentTransport struct{ base *http.Transport }

func (t boundedAgentTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := t.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	res.Body = http.MaxBytesReader(nil, res.Body, 1<<20)
	return res, nil
}

// DelegateText sends exactly one approved text message to an A2A 0.3
// JSON-RPC agent. It never follows an instruction found in the response.
func DelegateText(ctx context.Context, endpoint, id, text string) (string, string, string) {
	if !publicAgentEndpoint(endpoint) {
		return "failed", "地址不符合外部委托限制，未发送。", ""
	}
	transport := &http.Transport{DialContext: dialAgent, DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: boundedAgentTransport{transport}, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return sendText(ctx, a2aclient.NewJSONRPCTransport(endpoint, client), id, text)
}

// ReadAgentTask makes a read-only tasks/get request, never a message/send retry.
func ReadAgentTask(ctx context.Context, endpoint, remoteID string) (string, string, string) {
	if !publicAgentEndpoint(endpoint) || remoteID == "" {
		return "unknown", "", ""
	}
	return DelegateText(ctx, endpoint, remoteID, "")
}

func sendText(ctx context.Context, rpc a2aclient.Transport, id, text string) (string, string, string) {
	var result a2a.SendMessageResult
	var err error
	if text == "" {
		result, err = rpc.GetTask(ctx, &a2a.TaskQueryParams{ID: a2a.TaskID(id), HistoryLength: new(0)})
	} else {
		msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.TextPart{Text: text})
		msg.ID = id
		result, err = rpc.SendMessage(ctx, &a2a.MessageSendParams{Message: msg, Config: &a2a.MessageSendConfig{AcceptedOutputModes: []string{"text/plain"}, Blocking: new(false), HistoryLength: new(0)}})
	}
	if destroyErr := rpc.Destroy(); destroyErr != nil && err == nil {
		err = destroyErr
	}
	if errors.Is(err, domain.ErrForbidden) {
		return "failed", "地址不符合外部委托限制。", ""
	}
	if err != nil {
		return "unknown", "未收到可核实的响应。请向对方核对，不会自动重发。", ""
	}
	var parts []string
	collect := func(content a2a.ContentParts) {
		for _, part := range content {
			switch v := part.(type) {
			case a2a.TextPart:
				parts = append(parts, v.Text)
			case *a2a.TextPart:
				if v != nil {
					parts = append(parts, v.Text)
				}
			}
		}
	}
	remoteID := ""
	state := "replied"
	switch v := result.(type) {
	case *a2a.Message:
		if v == nil || v.Role != a2a.MessageRoleAgent {
			return "unknown", "未收到有效的 Agent 回复。", ""
		}
		collect(v.Parts)
	case *a2a.Task:
		if v == nil || v.ID == "" {
			return "unknown", "对方没有返回有效的任务标识。", ""
		}
		remoteID = string(v.ID)
		if len(remoteID) > 512 {
			return "unknown", "无效任务标识", ""
		}
		state = "accepted"
		if v.Status.State == a2a.TaskStateCompleted {
			state = "replied"
		} else if v.Status.State.Terminal() {
			state = "failed"
		}
		parts = append(parts, fmt.Sprintf("对方任务 %s · %s", v.ID, v.Status.State))
		if v.Status.Message != nil {
			collect(v.Status.Message.Parts)
		}
		for _, a := range v.Artifacts {
			if a != nil {
				collect(a.Parts)
			}
		}
	default:
		return "unknown", "对方返回的内容不受支持。", ""
	}
	body := strings.TrimSpace(strings.Join(parts, "\n"))
	if body == "" {
		return "unknown", "对方没有返回文字结果。", ""
	}
	if runes := []rune(body); len(runes) > 4096 {
		body = string(runes[:4096]) + "…（已截断）"
	}
	return state, body, remoteID
}
