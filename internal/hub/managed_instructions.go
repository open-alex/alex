package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// Immutable revisions live in the Hub DB, outside the searchable knowledge tree.
// Serializing publication with settingsMu also protects the stale-editor check.
const instructionPrefix = "owner-instructions:"
const instructionMaxBytes = 16 << 10

type instructionVersion struct {
	Revision    int    `json:"revision"`
	Markdown    string `json:"markdown"`
	Web         bool   `json:"web"`
	Feishu      bool   `json:"feishu"`
	PublishedAt string `json:"published_at"`
}

type storedInstruction struct {
	instructionVersion
	OwnerScope string `json:"owner_scope,omitempty"`
}

func (h *Hub) latestInstructions(ctx context.Context) (storedInstruction, error) {
	var raw string
	var v storedInstruction
	err := h.store.Reader().QueryRowContext(ctx, "SELECT value FROM system_state WHERE key GLOB 'owner-instructions:*' ORDER BY key DESC LIMIT 1").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	err = json.Unmarshal([]byte(raw), &v)
	return v, err
}

func (h *Hub) instructionSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	binding := feishuOwnerBinding(h.GetFeishuConfig(ctx))
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		var input instructionVersion
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF {
			http.Error(w, say.T("指令格式无效"), http.StatusBadRequest)
			return
		}
		input.Markdown = strings.TrimSpace(input.Markdown)
		if len(input.Markdown) > instructionMaxBytes || strings.ContainsRune(input.Markdown, 0) || store.RedactAndBoundPreview(input.Markdown, instructionMaxBytes) != input.Markdown {
			http.Error(w, say.T("请移除凭据或无效字符，并将指令限制在 16 KiB 以内"), http.StatusBadRequest)
			return
		}
		if input.Markdown == "" && (input.Web || input.Feishu) {
			http.Error(w, say.T("请填写指令或关闭全部来源"), http.StatusBadRequest)
			return
		}
		if input.Feishu && binding == "" {
			http.Error(w, say.T("请先配置已验证的飞书本人私聊"), http.StatusBadRequest)
			return
		}
		current, err := h.latestInstructions(ctx)
		if err != nil {
			http.Error(w, say.T("无法确认当前版本"), http.StatusInternalServerError)
			return
		}
		if input.Revision != current.Revision {
			http.Error(w, say.T("其他窗口已发布新版，请刷新后重新比较"), http.StatusConflict)
			return
		}
		next := storedInstruction{instructionVersion: input}
		if input.Feishu {
			next.OwnerScope = binding
		}
		next.PublishedAt = h.now().UTC().Format(time.RFC3339)
		next.Revision++
		data, err := json.Marshal(next)
		if err == nil {
			_, err = h.store.Writer().ExecContext(ctx, "INSERT INTO system_state(key,value) VALUES(?,?)", fmt.Sprintf("%s%020d", instructionPrefix, next.Revision), string(data))
		}
		if err != nil {
			http.Error(w, say.T("指令未发布，请重新加载"), http.StatusInternalServerError)
			return
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rows, err := h.store.Reader().QueryContext(ctx, "SELECT value FROM system_state WHERE key GLOB 'owner-instructions:*' ORDER BY key DESC")
	if err != nil {
		http.Error(w, say.T("无法读取指令"), http.StatusInternalServerError)
		return
	}
	defer func() { _ = rows.Close() }()
	history := []instructionVersion{}
	for rows.Next() {
		var v storedInstruction
		var raw string
		if rows.Scan(&raw) != nil || json.Unmarshal([]byte(raw), &v) != nil {
			http.Error(w, say.T("指令版本损坏"), http.StatusInternalServerError)
			return
		}
		// A replaced connector must be explicitly re-authorized, even on rollback.
		v.Feishu = v.Feishu && binding != "" && v.OwnerScope == binding
		history = append(history, v.instructionVersion)
	}
	if rows.Err() != nil {
		http.Error(w, say.T("无法读取版本记录"), http.StatusInternalServerError)
		return
	}
	writeJSON(w, 200, map[string]any{"versions": history, "feishu_available": binding != ""})
}
