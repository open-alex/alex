package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// The tables of an agent and its one persona as every release before the
// profiles made them, with what the first start put in and a conversation on it.
const beforeProfiles = `
CREATE TABLE system_state (key TEXT PRIMARY KEY, value TEXT NOT NULL);
INSERT INTO system_state VALUES('hub_instance_id','hub_old'),('schema_version','6'),('restore_flag','0');
CREATE TABLE agents (
	id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, system_prompt TEXT NOT NULL DEFAULT '',
	default_persona_id TEXT NOT NULL DEFAULT '', default_model TEXT NOT NULL DEFAULT '',
	slot_cap INTEGER NOT NULL DEFAULT 2, created_at TEXT NOT NULL);
CREATE TABLE personas (
	id TEXT PRIMARY KEY, agent_id TEXT NOT NULL, name TEXT NOT NULL, style_prompt TEXT NOT NULL DEFAULT '',
	tool_allow_json TEXT NOT NULL DEFAULT '[]', response_budget_tokens INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL, UNIQUE(agent_id, name));
CREATE TABLE chats (
	id TEXT PRIMARY KEY, channel TEXT NOT NULL, external_chat_id TEXT NOT NULL, agent_id TEXT NOT NULL,
	persona_id TEXT NOT NULL DEFAULT '', active_thread_id TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL,
	UNIQUE(channel, external_chat_id));
INSERT INTO agents VALUES('agt_old','alex','You are Alex.','per_old','default',2,'2026-07-01T00:00:00Z');
INSERT INTO personas VALUES('per_old','agt_old','chief-of-staff','Be concise.','["read","write"]',0,'2026-07-01T00:00:00Z');
INSERT INTO chats VALUES('cht_old','web','main','agt_old','per_old','','2026-07-01T00:00:00Z');
`

func TestTheStartupPairOfAnOlderDatabaseStaysTheOwnersOwnAlex(t *testing.T) {
	ctx, path := t.Context(), filepath.Join(t.TempDir(), "alex.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = raw.ExecContext(ctx, beforeProfiles); err != nil {
		t.Fatal(err)
	}
	if err = raw.Close(); err != nil {
		t.Fatal(err)
	}
	for _, round := range []string{"upgrade", "next start"} {
		s, err := Open(ctx, path)
		if err != nil {
			t.Fatal(round, err)
		}
		agent, err := s.GetAgentByName(ctx, "alex")
		if err != nil || agent.ID != "agt_old" || agent.DefaultPersonaID != "per_old" || agent.SystemPrompt != "You are Alex." {
			t.Fatalf("%s: agent %+v %v", round, agent, err)
		}
		byName, err := s.GetPersonaByName(ctx, "chief-of-staff")
		if err != nil || byName.ID != "per_old" || byName.StylePrompt != "Be concise." || len(byName.ToolAllow) != 2 {
			t.Fatalf("%s: persona %+v %v", round, byName, err)
		}
		chat, err := s.GetChat(ctx, "cht_old")
		if err != nil || chat.AgentID != agent.ID || chat.PersonaID != byName.ID {
			t.Fatalf("%s: conversation %+v %v", round, chat, err)
		}
		list, err := s.ListProfiles(ctx)
		if err != nil || len(list) != 0 {
			t.Fatalf("%s: the owner's own Alex is not a profile: %+v %v", round, list, err)
		}
		// The release before this one asks for a persona by its agent.
		var id string
		if err = s.Reader().QueryRowContext(ctx, `SELECT id FROM personas WHERE agent_id=? AND name=?`, "agt_old", "chief-of-staff").Scan(&id); err != nil || id != "per_old" {
			t.Fatalf("%s: stepping back a release: %q %v", round, id, err)
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func draft(name string) ProfileSave {
	return ProfileSave{ProfileContent: domain.ProfileContent{
		Name: name, Solves: "回答支付接口的问题", NotFor: "不管部署", Style: "先说结论", Skills: []string{"triage"},
		Tools:       []domain.ProfileTool{{Service: "logs", Tool: "search", Digest: "d1"}},
		Repos:       []domain.ProfileItem{{ID: "repo_pay", Name: "pay"}},
		Docs:        []domain.ProfileItem{{ID: "doc_guide", Name: "接入手册"}},
		WaitMinutes: 3,
	}}
}

func mustProfile(t *testing.T, p domain.Profile, err error) domain.Profile {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAProfileKeepsEveryVersionAndGoesBack(t *testing.T) {
	ctx := t.Context()
	s, dir := openTestStore(t)
	made, err := s.CreateProfile(ctx, draft("支付答疑"))
	one := mustProfile(t, made, err)
	if one.Revision != 1 || !one.Enabled || one.Style != "先说结论" || one.Tools[0].Service != "logs" || one.Docs[0].Name != "接入手册" {
		t.Fatalf("saved %+v", one)
	}
	change := ProfileSave{ProfileContent: one.ProfileContent, Base: 1}
	change.Style, change.CodeDetails, change.Repos = "一句话说完", true, nil
	changed, err := s.SaveProfile(ctx, one.ID, change)
	two := mustProfile(t, changed, err)
	if two.Revision != 2 || two.Style != "一句话说完" || !two.CodeDetails || len(two.Repos) != 0 {
		t.Fatalf("changed %+v", two)
	}
	if _, err = s.SaveProfile(ctx, one.ID, change); !errors.Is(err, ErrProfileChanged) {
		t.Fatalf("a save from an older page went through: %v", err)
	}
	change.Base = 2
	if same, err := s.SaveProfile(ctx, one.ID, change); err != nil || same.Revision != 2 {
		t.Fatalf("saving nothing new made version %d: %v", same.Revision, err)
	}
	returned, err := s.ReturnProfile(ctx, one.ID, 2, 1)
	three := mustProfile(t, returned, err)
	before, _ := json.Marshal(one.ProfileContent)
	after, _ := json.Marshal(three.ProfileContent)
	if three.Revision != 3 || string(before) != string(after) {
		t.Fatalf("went back to\n%s\nfrom\n%s", after, before)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Open(ctx, filepath.Join(dir, "alex.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = again.Close() }()
	versions, err := again.ProfileVersions(ctx, one.ID)
	if err != nil || len(versions) != 3 || versions[0].Revision != 3 || versions[1].Style != "一句话说完" || versions[2].Style != "先说结论" {
		t.Fatalf("versions after a restart %+v %v", versions, err)
	}
	if _, err = again.ReturnProfile(ctx, one.ID, 3, 9); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("went back to a version that never was: %v", err)
	}
}

// Two of one name could not be told apart where one is to share with the other.
func TestNoTwoProfilesHaveOneName(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	made, err := s.CreateProfile(ctx, draft("支付答疑"))
	first := mustProfile(t, made, err)
	renamed := ProfileSave{ProfileContent: first.ProfileContent, Base: 1}
	renamed.Name = "支付"
	if _, err = s.SaveProfile(ctx, first.ID, renamed); err != nil {
		t.Fatal(err)
	}
	made, err = s.CreateProfile(ctx, draft("支付答疑"))
	second := mustProfile(t, made, err)
	if _, err = s.CreateProfile(ctx, draft("支付")); !say.Ours(err) {
		t.Fatalf("made a second one: %v", err)
	}
	if _, err = s.ReturnProfile(ctx, first.ID, 2, 1); !say.Ours(err) {
		t.Fatalf("went back to a name that %s has now: %v", second.ID, err)
	}
	if now, err := s.GetProfile(ctx, first.ID); err != nil || now.Name != "支付" || now.Revision != 2 {
		t.Fatalf("%+v %v", now, err)
	}
}

func TestTwoProfilesShareHalfOfEachOther(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	made, err := s.CreateProfile(ctx, draft("支付答疑"))
	first := mustProfile(t, made, err)
	in := draft("退款答疑")
	in.Style, in.Skills, in.StyleOf = "这句不该留下", nil, first.ID
	in.Docs = []domain.ProfileItem{{ID: "doc_refund", Name: "退款手册"}}
	made, err = s.CreateProfile(ctx, in)
	second := mustProfile(t, made, err)
	if second.PersonaID != first.PersonaID || second.AgentID == first.AgentID || second.Style != "先说结论" || second.Docs[0].ID != "doc_refund" {
		t.Fatalf("one way to talk, two sets of material: %+v", second)
	}
	// Whatever one says about the shared half holds for both, and both can go back.
	change := ProfileSave{ProfileContent: second.ProfileContent, Base: second.Revision}
	change.Style = "多用例子"
	if _, err = s.SaveProfile(ctx, second.ID, change); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetProfile(ctx, first.ID)
	first = mustProfile(t, got, err)
	if first.Style != "多用例子" || first.Revision != 2 || first.Docs[0].ID != "doc_guide" {
		t.Fatalf("the one it is shared with: %+v", first)
	}
	// Going back is for this one alone.
	got, err = s.ReturnProfile(ctx, first.ID, 2, 1)
	first = mustProfile(t, got, err)
	got, err = s.GetProfile(ctx, second.ID)
	second = mustProfile(t, got, err)
	if first.Style != "先说结论" || second.Style != "多用例子" || first.PersonaID == second.PersonaID {
		t.Fatalf("going back reached the other one: %+v %+v", first, second)
	}
	// The other way round: the same material, each in its own words.
	change = ProfileSave{ProfileContent: second.ProfileContent, Base: second.Revision, SourcesOf: first.ID}
	got, err = s.SaveProfile(ctx, second.ID, change)
	alone := second.AgentID
	second = mustProfile(t, got, err)
	if second.AgentID != first.AgentID || second.Docs[0].ID != "doc_guide" || second.Style != "多用例子" {
		t.Fatalf("shared material: %+v", second)
	}
	if _, err = s.GetAgent(ctx, alone); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("its own material, which nobody uses any more, stayed", err)
	}
	change = ProfileSave{ProfileContent: second.ProfileContent, Base: second.Revision, SourcesOf: ProfileOwn}
	change.Docs = nil
	got, err = s.SaveProfile(ctx, second.ID, change)
	second = mustProfile(t, got, err)
	if got, err = s.GetProfile(ctx, first.ID); err != nil || len(got.Docs) != 1 || len(second.Docs) != 0 {
		t.Fatalf("its own copy still reached the other one: %+v %v", got, err)
	}
	for _, wrong := range []string{second.ID, "prf_nowhere"} {
		change = ProfileSave{ProfileContent: second.ProfileContent, Base: second.Revision, StyleOf: wrong}
		if _, err = s.SaveProfile(ctx, second.ID, change); !say.Ours(err) {
			t.Fatalf("shared with %q: %v", wrong, err)
		}
	}
}

func TestDeletingAProfileTakesItsKeyAndLeavesWhatOthersUse(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	key, _, err := GenerateRecoveryKey()
	if err != nil {
		t.Fatal(err)
	}
	vault, err := NewVault(s, key)
	if err != nil {
		t.Fatal(err)
	}
	made, err := s.CreateProfile(ctx, draft("支付答疑"))
	first := mustProfile(t, made, err)
	in := draft("退款答疑")
	in.StyleOf = first.ID
	made, err = s.CreateProfile(ctx, in)
	second := mustProfile(t, made, err)
	for _, name := range []string{"key_old", "key_new"} {
		if err = vault.SetSecret(ctx, name, "channel:feishu", "mock"); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.SetProfileBot(ctx, first.ID, domain.ProfileBot{AppID: "cli_old", Brand: "feishu", Owner: "ou_a", Secret: "key_old"}); err != nil {
		t.Fatal(err)
	}
	if err = s.SetProfileBot(ctx, second.ID, domain.ProfileBot{AppID: "cli_old", Brand: "feishu", Owner: "ou_a", Secret: "key_old"}); !errors.Is(err, ErrProfileBotUsed) {
		t.Fatal("two profiles answer with one bot", err)
	}
	if err = s.SetProfileBot(ctx, first.ID, domain.ProfileBot{AppID: "cli_new", Brand: "feishu", Owner: "ou_b", Secret: "key_new"}); err != nil {
		t.Fatal(err)
	}
	if vault.HasSecret(ctx, "key_old") || !vault.HasSecret(ctx, "key_new") {
		t.Fatal("another bot leaves the key of the one before behind")
	}
	if err = s.SetProfileEnabled(ctx, first.ID, false); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetProfile(ctx, first.ID)
	first = mustProfile(t, got, err)
	if first.Enabled || first.Bot.AppID != "cli_new" || first.Revision != 1 {
		t.Fatalf("the bot and the switch are no new version: %+v", first)
	}
	if err = s.DeleteProfile(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.GetProfile(ctx, first.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("still there", err)
	}
	if err = s.DeleteProfile(ctx, first.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("deleted twice", err)
	}
	if versions, err := s.ProfileVersions(ctx, first.ID); err != nil || len(versions) != 0 || vault.HasSecret(ctx, "key_new") {
		t.Fatalf("left behind: %+v %v", versions, err)
	}
	if got, err = s.GetProfile(ctx, second.ID); err != nil || got.Style != "先说结论" {
		t.Fatalf("the other one lost its way to talk: %+v %v", got, err)
	}
	if _, err = s.GetAgent(ctx, first.AgentID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("material nobody uses stayed", err)
	}
	// A conversation keeps what it was started with.
	if _, err = s.UpsertChat(ctx, domain.Chat{Channel: "feishu", ExternalChatID: "external", AgentID: second.AgentID, PersonaID: second.PersonaID}); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteProfile(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.GetPersona(ctx, second.PersonaID); err != nil {
		t.Fatal("a conversation lost its persona", err)
	}
}

// What two profiles share was maybe changed for the other one's sake since, so
// going back never takes the sharing up again.
func TestGoingBackMakesItItsOwn(t *testing.T) {
	ctx := t.Context()
	s, _ := openTestStore(t)
	made, err := s.CreateProfile(ctx, draft("甲"))
	first := mustProfile(t, made, err)
	made, err = s.CreateProfile(ctx, draft("乙"))
	second := mustProfile(t, made, err)
	save := ProfileSave{ProfileContent: second.ProfileContent, Base: 1, StyleOf: first.ID, SourcesOf: first.ID}
	save.Solves = "回答退款接口的问题"
	if _, err = s.SaveProfile(ctx, second.ID, save); err != nil {
		t.Fatal(err)
	}
	for back, base := range []int64{2, 3} {
		if made, err = s.ReturnProfile(ctx, second.ID, base, int64(back+1)); err != nil || made.PersonaID == first.PersonaID || made.AgentID == first.AgentID {
			t.Fatalf("back at version %d: %+v %v", back+1, made, err)
		}
	}
	save = ProfileSave{ProfileContent: made.ProfileContent, Base: 4}
	save.Style, save.Docs = "只有乙这么说", nil
	if _, err = s.SaveProfile(ctx, second.ID, save); err != nil {
		t.Fatal(err)
	}
	now, err := s.GetProfile(ctx, first.ID)
	if err != nil || now.Revision != 1 || !reflect.DeepEqual(now.ProfileContent, first.ProfileContent) {
		t.Fatalf("the other one changed too: %+v %v", now, err)
	}
	versions, err := s.ProfileVersions(ctx, second.ID)
	if err != nil || len(versions) != 5 {
		t.Fatalf("%+v %v", versions, err)
	}
	for _, v := range versions {
		if shared := v.Revision == 2; (len(v.StyleWith) == 1) != shared || (len(v.SourcesWith) == 1) != shared {
			t.Errorf("version %d shared with %v and %v", v.Revision, v.StyleWith, v.SourcesWith)
		}
	}
}

func TestWhatIsStillInUseOutlivesItsProfile(t *testing.T) {
	for name, use := range map[string]struct {
		begin         func(*testing.T, *Store, domain.Profile) error
		agent, person bool
	}{
		"没人用": {begin: func(*testing.T, *Store, domain.Profile) error { return nil }},
		"会话": {func(t *testing.T, s *Store, p domain.Profile) error {
			_, err := s.UpsertChat(t.Context(), domain.Chat{Channel: "feishu", ExternalChatID: "oc_1", AgentID: p.AgentID, PersonaID: p.PersonaID})
			return err
		}, true, true},
		"话题": {func(t *testing.T, s *Store, p domain.Profile) error {
			_, err := s.CreateThread(t.Context(), domain.Thread{ChatID: "cht_1", AgentID: p.AgentID, PersonaID: p.PersonaID}, ByOwner)
			return err
		}, true, true},
		"任务": {func(t *testing.T, s *Store, p domain.Profile) error {
			_, _, err := s.CreateMission(t.Context(), domain.Mission{AgentID: p.AgentID, Title: "对账"}, "对账", nil, nil, "")
			return err
		}, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s, _ := openTestStore(t)
			made, err := s.CreateProfile(ctx, draft("支付答疑"))
			p := mustProfile(t, made, err)
			if err = use.begin(t, s, p); err != nil {
				t.Fatal(err)
			}
			if err = s.DeleteProfile(ctx, p.ID); err != nil {
				t.Fatal(err)
			}
			if _, err = s.GetAgent(ctx, p.AgentID); (err == nil) != use.agent {
				t.Errorf("material: %v", err)
			}
			if _, err = s.GetPersona(ctx, p.PersonaID); (err == nil) != use.person {
				t.Errorf("way to talk: %v", err)
			}
		})
	}
}
