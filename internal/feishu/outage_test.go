package feishu

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// What did not get an answer goes no other way, which has a number of its own.
func TestWhatIsAnOutage(t *testing.T) {
	two := []map[string]any{{"n": 1}, {"n": 2}}
	for _, tc := range []struct {
		name         string
		status, code int
		page         bool // something on the way answers in its place
		first        bool // the first of two parts gets there
		out, unsure  bool
		sends        int
	}{
		{name: "内容不合法", status: 400, code: 230099, sends: 2},
		{name: "没有权限", status: 400, code: 230027, sends: 1},
		{name: "限流", status: 429, code: 99991400, out: true, sends: 3},
		{name: "飞书出错", status: 500, code: 1, out: true, unsure: true, sends: 1},
		{name: "正在发", status: 400, code: 230049, out: true, unsure: true, sends: 1},
		{name: "代理的错误页", status: 502, page: true, out: true, unsure: true, sends: 1},
		{name: "两段只到了一段，再限流", status: 429, code: 99991400, first: true, out: true, unsure: true, sends: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sends := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/internal"):
					_, _ = fmt.Fprint(w, `{"code":0,"tenant_access_token":"t","expire":7200}`)
					return
				case tc.page:
					w.Header().Set("Content-Type", "text/html")
				}
				if sends++; tc.first && sends == 1 {
					_, _ = fmt.Fprint(w, `{"code":0,"data":{"message_id":"om_1"}}`)
					return
				}
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, `{"code":%d,"msg":"no"}`, tc.code)
			}))
			defer srv.Close()
			c := NewOpenLarkClientWithBaseURL("feishu", "cli_a", "s", srv.URL)
			cards := two
			if !tc.first {
				cards = two[:1]
			}
			_, err := c.SendReplyCards(t.Context(), ReplyTarget{ChatID: "oc_dm", OriginMessageID: "om_his", ChatType: "p2p"}, cards, "k")
			if err == nil || Outage(err) != tc.out || tc.out && MayHaveArrived(err) != tc.unsure || sends != tc.sends {
				t.Fatalf("outage %v, unsure %v, sent %d times: %v", Outage(err), MayHaveArrived(err), sends, err)
			}
		})
	}
	// Nobody is there at all.
	c := NewOpenLarkClientWithBaseURL("feishu", "cli_a", "s", "http://127.0.0.1:1")
	if _, err := c.SendReplyCards(t.Context(), ReplyTarget{ChatID: "oc_dm", ChatType: "p2p"}, two[:1], "k"); !Outage(err) || MayHaveArrived(err) {
		t.Fatal(err)
	}
}
