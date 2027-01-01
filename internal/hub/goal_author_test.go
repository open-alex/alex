package hub

import (
	"net/http"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// Whose goal it is comes from who asks, never from what the request says. A goal
// signed as Alex's own would close without the owner's word.
func TestAGoalIsSignedWithWhoAsks(t *testing.T) {
	const forged, wanted = "登录页下线", "登录页改版上线"
	for name, tc := range map[string]struct {
		via func(*http.Request)
		who string
	}{
		"本机":   {viaLocal, "owner"},
		"域名":   {viaDomain, "owner"},
		"命令行":  {noOwner, "cli"},
		"协作者":  {asPrincipal("ops", "ops-token"), "principal:ops"},
		"假冒的人": {asPrincipal(alexAuthor, "x-token"), "principal:" + alexAuthor},
	} {
		for _, sign := range []string{alexAuthor, "owner", "condition"} {
			t.Run(name+"自称"+sign, func(t *testing.T) {
				h, cmds := ownerSite(t)
				addTestCollaborator(t, h)
				if _, err := h.UpsertPrincipal(t.Context(), Principal{ID: "owner", Role: RoleOwner}, Principal{ID: alexAuthor, Role: RoleCollaborator, TokenHash: HashPrincipalToken("x-token")}); err != nil {
					t.Fatal(err)
				}
				tid, mid := goalReached(t, h, cmds, sayOnWeb(viaDomain), nil)
				post := func(path string, body map[string]any) (int, string) {
					body["author_id"] = sign
					w := webCall(t, h, "POST", "/api/v1/missions"+path, body, tc.via)
					return w.Code, w.Body.String()
				}
				his := tc.who == "owner"
				allowed := func(what string, code int, body string) {
					t.Helper()
					if want := map[bool]int{true: 200, false: 403}[his]; code != want {
						t.Fatalf("%s: %d %s", what, code, body)
					}
					m, rev := latestGoal(t, h, mid)
					if his && rev.Goal != wanted || !his && (rev.Goal != "登录页上线" || m.CurrentRevisionNo != 1) || rev.AuthorID != "owner" {
						t.Fatalf("%s: %+v", what, rev)
					}
				}
				code, body := post("/"+string(mid)+"/instruct", map[string]any{"instruction": "照这个做", "goal": wanted, "thread_id": tid})
				allowed("instruct", code, body)
				if his {
					finishReply(t, h, nextDispatch(t, cmds))
				} else {
					nothingMore(t, cmds)
				}
				code, body = post("/"+string(mid)+"/revise", map[string]any{"goal": wanted, "reason": "改一下"})
				allowed("revise", code, body)

				// Without a goal it is only something to do, and signed as well.
				if code, body = post("/"+string(mid)+"/instruct", map[string]any{"instruction": "看一下进度", "thread_id": tid}); code != 200 {
					t.Fatalf("%d %s", code, body)
				}
				items, err := h.store.ListMissionMailbox(t.Context(), mid)
				if err != nil || items[len(items)-1].AuthorID != tc.who {
					t.Fatalf("%+v %v", items, err)
				}

				// A goal of their own is theirs to change, and says so.
				if code, body = post("", map[string]any{"title": "发布说明", "goal": forged}); code != 200 {
					t.Fatalf("%d %s", code, body)
				}
				list, err := h.store.ListMissions(t.Context(), 20)
				if err != nil {
					t.Fatal(err)
				}
				for _, m := range list {
					if m.Title != "发布说明" {
						continue
					}
					if _, rev := latestGoal(t, h, m.ID); rev.AuthorID != tc.who {
						t.Fatalf("created by %q", rev.AuthorID)
					}
					if code, body = post("/"+string(m.ID)+"/revise", map[string]any{"goal": wanted}); code != 200 {
						t.Fatalf("their own: %d %s", code, body)
					}
					if _, rev := latestGoal(t, h, m.ID); rev.AuthorID != tc.who || rev.Goal != wanted {
						t.Fatalf("%+v", rev)
					}
					return
				}
				t.Fatal("no goal was created")
			})
		}
	}
}

// The worst of it: a goal that others had signed as Alex's closed by itself.
func TestOthersCannotLetAGoalCloseByItself(t *testing.T) {
	for name, via := range map[string]func(*http.Request){"命令行": noOwner, "协作者": asPrincipal("ops", "ops-token")} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			addTestCollaborator(t, h)
			tid := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "登录页你盯到上线"}, viaDomain).ThreadID
			cmd := nextDispatch(t, cmds)
			mid := domain.MissionID(asks(t, h, cmd, map[string]any{"action": "goal", "hold": true, "goal": "登录页上线"})["mission_id"].(string))
			webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/revise", map[string]any{"goal": "登录页上线", "author_id": alexAuthor}, via)
			finishReply(t, h, cmd)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "接着做", "thread_id": string(tid)}, viaDomain)
			edited(t, h, nextDispatch(t, cmds), "b", "c")
			passes(t, h, mid)
			if s := missionStatus(t, h, mid); s != domain.MissionActive {
				t.Fatalf("it is %s without the owner's word", s)
			}
			waitsForWord(t, h, mid, "")
		})
	}
}
