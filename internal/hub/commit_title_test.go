package hub

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/store"
)

// naming answers what a commit is called, one line after another, and notes what it was
// told. Anything else is asked of nobody.
func (s *site) names(lines ...string) (told func() []string) {
	var asked []string
	s.mu.Lock()
	defer s.mu.Unlock()
	s.small = func(prompt string) string {
		if !strings.Contains(prompt, "git 提交说明") {
			return ""
		}
		asked = append(asked, prompt)
		return fmt.Sprintf(`{"title":%q}`, lines[min(len(asked), len(lines))-1])
	}
	return func() []string {
		s.mu.Lock()
		defer s.mu.Unlock()
		return slices.Clone(asked)
	}
}

func (s *site) called() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.titles)
}

// A commit says what was changed, in the way of the others there, and does not repeat
// the owner. Whatever becomes of the question, there is a line that says something.
func TestACommitSaysWhatWasChanged(t *testing.T) {
	const said = "把登录按钮改大一点。老板嫌它小"
	for name, c := range map[string]struct {
		lines  []string
		thread string
		want   string
		asked  int
	}{
		"问得到":      {[]string{"登录按钮加高到 44 像素。"}, "", "登录按钮加高到 44 像素", 1},
		"第一次照抄了原话": {[]string{"把登录按钮改大一点", "登录按钮加高"}, "", "登录按钮加高", 2},
		"一直照抄":     {[]string{"按老板的意思：把登录按钮改大一点"}, "", "更新 login.go", 2},
		"一直照抄，对话有自己的名字": {[]string{"把登录按钮改大一点"}, "登录按钮的尺寸", "登录按钮的尺寸", 2},
		"答得不像话":         {[]string{strings.Repeat("很长", 60)}, "", "更新 login.go", 1},
		"带着密钥":          {[]string{"换成 sk-ant-REDACTED"}, "", "换成 [REDACTED]", 1},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.recent = []string{"ui: 列表留白收紧", "ui: 标题改短"}
			told := s.names(c.lines...)
			s.checks("passed")
			tid := atHome(t, s.h, said, nil).ThreadID
			s.settle()
			if c.thread != "" {
				if _, err := s.h.store.Writer().ExecContext(t.Context(), `UPDATE threads SET title=? WHERE id=?`, c.thread, tid); err != nil {
					t.Fatal(err)
				}
			}
			turn := s.running()
			s.edit("login.go", "2")
			s.ends(turn, "done")
			s.settle()
			if got := s.called(); !slices.Equal(got, []string{c.want}) || len(s.left()) > 0 {
				t.Fatalf("%q，没提交的 %v", got, s.left())
			}
			asked := told()
			if len(asked) != c.asked {
				t.Fatalf("问了 %d 次", len(asked))
			}
			for _, part := range []string{said, "login.go", "ui: 列表留白收紧"} {
				if !strings.Contains(asked[0], part) {
					t.Errorf("没有把 %q 给它：%s", part, asked[0])
				}
			}
			if c.asked > 1 && !strings.Contains(asked[1], c.lines[0]+"」照抄了") {
				t.Errorf("没说照抄了哪一行：%s", asked[1])
			}
		})
	}
}

// What he once said of these lines counts for those that Alex writes too.
func TestACommitIsWrittenInHisWay(t *testing.T) {
	s := newSite(t)
	const way = "提交说明都用英文写"
	idx, err := sag2.Open(t.Context(), filepath.Join(t.TempDir(), "sag2.db"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	s.h.gateway.SetSAG2(idx)
	if w := webCall(t, s.h, "POST", "/api/v1/settings/memories", map[string]any{"title": "提交说明的语言", "content": way}, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	told := s.names("Make the login button taller")
	s.checks("passed")
	atHome(t, s.h, "把登录按钮改大一点", nil)
	s.settle()
	turn := s.running()
	s.edit("login.go", "2")
	s.ends(turn, "done")
	s.settle()
	if asked := told(); len(asked) != 1 || !strings.Contains(asked[0], "本人的习惯：\n") || !strings.Contains(asked[0], way) {
		t.Fatalf("没有把他的习惯给它：%q", asked)
	}
}

// The same change keeps its line, and one that goes on is called anew. What an undo
// brings back is named after what was undone.
func TestTheLineOfAChangeGoesWithIt(t *testing.T) {
	s := newSite(t)
	told := s.names("登录按钮加高", "登录按钮加高并换色")
	s.checks("review")
	tid := atHome(t, s.h, "把登录按钮改大一点", nil).ThreadID
	s.settle()
	turn := s.running()
	s.edit("login.go", "2")
	s.ends(turn, "done")
	s.settle()
	s.says(tid, "检查并提交", nil)
	s.settle()
	if got := s.called(); !slices.Equal(got, []string{"登录按钮加高"}) || len(told()) != 1 {
		t.Fatalf("%q，问了 %d 次", got, len(told()))
	}
	const did = "按钮从 36 加高到 44 像素。"
	if _, err := s.h.store.AppendMessage(t.Context(), domain.Message{ThreadID: tid, SenderType: "assistant", Content: did}); err != nil {
		t.Fatal(err)
	}
	s.checks("passed")
	turn = s.turn(tid, "颜色也换成绿的")
	s.edit("login.go", "3")
	s.ends(turn, "done")
	s.settle()
	if got := s.called(); !slices.Equal(got, []string{"登录按钮加高", "登录按钮加高并换色"}) || len(s.left()) > 0 {
		t.Fatalf("%q，没提交的 %v", got, s.left())
	}
	if last := told()[1]; !strings.Contains(last, "把登录按钮改大一点") || !strings.Contains(last, "颜色也换成绿的") {
		t.Fatalf("这处改动是两句话说出来的：%s", last)
	}
	if last := told()[1]; !strings.Contains(last, did) || !strings.Contains(last, "好了") { // the last answer may say very little
		t.Fatalf("做了什么写在前一个回答里：%s", last)
	}
	s.undo(turn)
	s.says(tid, "检查并提交", nil)
	s.settle()
	if got := s.called(); got[len(got)-1] != "撤销「登录按钮加高并换色」" || len(told()) != 2 {
		t.Fatalf("%q，问了 %d 次", got, len(told()))
	}
}

func TestQuotes(t *testing.T) {
	said := []store.Saying{{Text: "把登录按钮改大一点，老板嫌它小"}, {Text: "Make the export button green, please"}}
	for line, want := range map[string]bool{
		"把登录按钮改大一点":                        true, // all he said up to there
		"把登录按钮改大一点，老板嫌它小":                  true,
		"按钮：老板嫌它小":                         false, // four words of his say nothing
		"ui: 把登录按钮改大一点":                    true,
		"登录按钮加高到 44 像素":                    false,
		"UI: make the export button green": true,
		"Export button in green":           false,
		"":                                 true,
		"老板嫌它小":                            true,
	} {
		if quotes(line, said) != want {
			t.Errorf("%q: %v", line, !want)
		}
	}
}
