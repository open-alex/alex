package hub

import (
	"strings"
	"testing"
)

func TestExcerptShowsTheMatch(t *testing.T) {
	long := strings.Repeat("前文", 500) + "Rollback 之后" + strings.Repeat("后文", 500)
	for _, c := range []struct{ text, query, want string }{
		{"请先回滚再部署", "部署", "请先回滚再部署"},
		{long, "没有 rollback", "…" + strings.Repeat("前文", 10) + "Rollback 之后" + strings.Repeat("后文", 134) + "后…"},
		{strings.Repeat("前文", 500) + "回滚", "回滚", "…" + strings.Repeat("前文", 10) + "回滚"},
	} {
		if got := excerpt(c.text, strings.Fields(c.query), 20); got != c.want {
			t.Errorf("%q: got %q, want %q", c.query, got, c.want)
		}
	}
}
