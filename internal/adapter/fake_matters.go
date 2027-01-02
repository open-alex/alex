package adapter

import (
	"encoding/json"
	"strings"
)

// fakeMatters makes one matter of what each person newly said. Of a group that is
// only watched it keeps what calls itself 要紧, and takes everybody called there for
// the owner, as a model did.
func fakeMatters(p string) string {
	type reply struct {
		When string `json:"when"`
		Text string `json:"text"`
	}
	type matter struct {
		ID       string  `json:"id"`
		Title    string  `json:"title"`
		Need     bool    `json:"need"`
		Messages []int   `json:"messages"`
		Replies  []reply `json:"replies,omitempty"`
	}
	var in struct {
		Open []struct {
			ID string `json:"id"`
		} `json:"open"`
		Messages []struct {
			N    int    `json:"n"`
			New  bool   `json:"new"`
			Who  string `json:"who"`
			Text string `json:"text"`
		} `json:"messages"`
	}
	if json.Unmarshal([]byte(p[strings.LastIndexByte(p, '\n')+1:]), &in) != nil {
		return "cannot read it"
	}
	room, by, out := strings.Contains(p, "这是本人关注的群"), map[string]int{}, []matter{}
	for _, m := range in.Messages {
		if !m.New || m.Who == "本人" || room && !strings.Contains(m.Text, "要紧") {
			continue
		}
		i, ok := by[m.Who]
		if !ok {
			i, by[m.Who] = len(out), len(out)
			out = append(out, matter{Need: !room || strings.Contains(m.Text, "@")})
			if i < len(in.Open) {
				out[i].ID = in.Open[i].ID
			}
			if strings.HasSuffix(m.Text, "？") {
				out[i].Replies = []reply{{"可以", "可以，就这么办。"}, {"先不", "先等等，明天给你准信。"}}
			} else if !room {
				out[i].Replies = []reply{{"", "收到，我看一下。"}}
			}
		}
		out[i].Title, out[i].Messages = m.Text, append(out[i].Messages, m.N)
	}
	raw, _ := json.Marshal(map[string]any{"matters": out})
	return string(raw)
}
