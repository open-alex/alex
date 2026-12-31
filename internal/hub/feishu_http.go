package hub

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

// feishuRoutes belong to the owner: naming another account here hands Alex over,
// and the rest shows private messages and groups. Others see how it is set up
// and whether it is connected.
func feishuRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/channels/feishu/personal", func(w http.ResponseWriter, r *http.Request) {
		personalRoute(h, w, r)
	})
	handle := func(path string, next http.HandlerFunc) {
		mux.HandleFunc("/api/v1/channels/feishu/"+path, func(w http.ResponseWriter, r *http.Request) {
			if public := r.Method == http.MethodGet && (path == "config" || path == "status"); !public && !isOwner(h, r) {
				http.Error(w, say.T("飞书渠道只有本人能管理"), http.StatusForbidden)
				return
			}
			next(w, r)
		})
	}
	handle("config", func(w http.ResponseWriter, r *http.Request) {
		show := func(cfg domain.FeishuConfig) {
			writeJSON(w, http.StatusOK, struct {
				domain.FeishuConfig
				HubZone string `json:"hub_zone"`
			}{cfg, h.now().Local().Format("MST -07:00")})
		}
		switch r.Method {
		case http.MethodGet:
			show(h.GetFeishuConfig(r.Context()))
		case http.MethodPut, http.MethodPatch:
			var req struct {
				domain.FeishuConfig
				AppSecret string `json:"app_secret"`
				StartNow  bool   `json:"start_now"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			saved, err := h.SaveFeishuConfigWithSecret(r.Context(), req.FeishuConfig, req.AppSecret, req.StartNow)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			show(saved)
		case http.MethodDelete:
			if err := h.UnbindFeishu(r.Context()); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, http.StatusOK, h.FeishuStatus(r.Context()))
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	handle("register/start", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			BotName string `json:"bot_name"`
			Brand   string `json:"brand"`
			Again   bool   `json:"again"` // the bot there is, for what it lacks
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		app := ""
		if req.Again {
			cfg := h.GetFeishuConfig(r.Context())
			app, req.Brand = cfg.AppID, cfg.Brand
		}
		view, err := startRegistration(r.Context(), h, req.BotName, req.Brand, "", app)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(w, http.StatusOK, view)
	})

	handle("register/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost { // see TestNoDoorIsForReading
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		sessID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/channels/feishu/register/"), "/")
		if sessID == "" || strings.Contains(sessID, "/") {
			http.NotFound(w, r)
			return
		}
		view, err := h.PollFeishuRegistration(r.Context(), sessID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(w, http.StatusOK, view)
	})

	handle("test", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req feishu.TestRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		writeJSON(w, http.StatusOK, h.TestFeishuConnection(r.Context(), req))
	})

	handle("test-message", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := h.SendFeishuTestMessage(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"sent": true})
	})

	handle("status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		st := h.FeishuStatus(r.Context())
		if isOwner(h, r) {
			st.RefusedDM = refusedFeishuDM(h, h.GetFeishuConfig(r.Context()))
		}
		writeJSON(w, http.StatusOK, st)
	})

	handle("start", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := h.StartFeishu(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, h.FeishuStatus(r.Context()))
	})

	handle("stop", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		h.StopFeishu(r.Context())
		writeJSON(w, http.StatusOK, h.FeishuStatus(r.Context()))
	})

	handle("webhook", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// The HTTP sandbox cannot authenticate an OpenLark sender.
		if cfg := h.GetFeishuConfig(r.Context()); cfg.Mode == "ws" && cfg.OwnerOpenID != "" {
			http.Error(w, "use the configured Feishu connector", http.StatusForbidden)
			return
		}
		var ev FeishuInboundEvent
		if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		res, err := h.HandleFeishuInbound(r.Context(), ev)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	handle("recall", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			MessageID string `json:"message_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.MessageID == "" {
			http.Error(w, "message_id required", http.StatusBadRequest)
			return
		}
		msg, err := h.HandleFeishuRecall(r.Context(), body.MessageID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, http.StatusOK, msg)
	})
}
