package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// Where finished work of a project goes, is for the owner to say, once and on his page.
// Every turn that works for him there is told, and Alex looks up itself what was pushed.

const (
	// handInNowhere is for a conversation that was told otherwise before.
	handInNowhere = "[交付方式] 这里没有定过推送、开 PR 或上线，前面说的不再适用：做完、验证过、提交就行，不推送。本人在话里另说的照他说的办。"

	handInRest = "提交还是照平常的规矩。只答问题、没改文件的，或者本人在话里另说了怎么交的，不照这一条。做不到的，写明卡在哪一步、提交在哪个分支，不能说已经交付。"

	handInPR = "[交付方式] 本人给项目「%s」定的：改完、验证过、提交以后，推分支并开 PR。这一步他已经同意，不用再问。在这条对话自己的分支上推；直接在主分支上提交的，从那个提交另开一个分支再推。" +
		"不推主分支，不强推别人的分支，不合并 PR。这条对话已经开过 PR 的，接着更新那一个。回答里给出 PR 的网址，用 " + protocol.ProductTool + " 记下时带上提交和网址。" + handInRest

	handInRelease = "[交付方式] 本人给项目「%s」定的：改完、验证过、提交以后，按下面他写的办法上线。这一步他已经同意，不用再问，办法以外的步骤不在内。上线后核实生效，回答里写明在哪看。" + handInRest + "\n他写的办法：%s"

	pushedEvery = 10 * time.Minute
	pushedSince = 7 * 24 * time.Hour
)

// handInHere is what a turn in this conversation is told, which is nothing for one that does
// not work for him. A conversation that is not filed yet belongs to the project of its directory.
func handInHere(ctx context.Context, h *Hub, his bool, tid domain.ThreadID, node domain.NodeID, cwd string) *string {
	if !his {
		return nil
	}
	list, err := h.store.ListProjects(ctx)
	if err != nil {
		return nil // he has not taken it back either
	}
	id, err := h.store.ProjectOfThread(ctx, tid)
	if (err != nil || id == "") && cwd != "" {
		id, _, _ = projectAt(ctx, h, node, cwd)
	}
	words := ""
	for _, p := range list {
		if p.ID != id || p.HandIn == nil {
			continue
		}
		switch p.HandIn.To {
		case store.HandInPR:
			words = fmt.Sprintf(handInPR, p.Name)
		case store.HandInRelease:
			words = fmt.Sprintf(handInRelease, p.Name, p.HandIn.How)
		}
	}
	return &words
}

func projectRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/projects/policy", h.projectPolicy)
	mux.HandleFunc("PUT /api/v1/projects/hand-in", func(w http.ResponseWriter, r *http.Request) {
		if !h.ownerWorkspace(r) {
			http.Error(w, say.T("请在本人网页选做完以后怎么交"), http.StatusForbidden)
			return
		}
		var body struct {
			ProjectID string `json:"project_id"`
			store.HandIn
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&body) != nil || body.ProjectID == "" {
			http.Error(w, say.T("请求格式无效"), http.StatusBadRequest)
			return
		}
		if scrub(body.How) != body.How {
			http.Error(w, say.T("这里像是写了凭据。只写它放在哪、怎么取"), http.StatusBadRequest)
			return
		}
		if err := h.store.SetHandIn(r.Context(), body.ProjectID, body.HandIn); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		h.bus.Publish("project.updated", map[string]any{"id": body.ProjectID})
		writeJSON(w, http.StatusOK, map[string]any{"project_id": body.ProjectID})
	})
}

// lookForPushed asks again about commits that were only on their device: he may have
// pushed them since, or another conversation did.
func lookForPushed(ctx context.Context, h *Hub) {
	list, err := h.store.UnpushedProducts(ctx, h.now().Add(-pushedSince))
	if err != nil {
		deviceLog.Printf("products: cannot look up what was pushed: %v", err)
		return
	}
	for _, p := range list {
		if !h.nodes.IsOnline(p.Node) {
			continue
		}
		facts, err := commitFactsOf(ctx, h, p, "")
		if err != nil || facts.Commit == "" || facts.Unpushed {
			continue
		}
		if h.store.Pushed(ctx, p.ID) == nil {
			h.bus.Publish("results.updated", map[string]any{})
			h.bus.Publish("thread.updated", map[string]any{"thread_id": p.Thread})
		}
	}
}
