package larkarchive

import (
	"encoding/json"
	"testing"
)

func TestOpenLarkChatLossDoesNotCrossScope(t *testing.T) {
	var rows []change
	if e := json.Unmarshal([]byte(`[
 {"seq":1,"kind":"chat","op":"upsert","chat":{"id":"11","name":"observed"}},
 {"seq":2,"kind":"chat","op":"delete","chat":"22"},
 {"seq":3,"kind":"chat","op":"delete","chat":"11"}
 ]`), &rows); e != nil {
		t.Fatal(e)
	}
	var p Page
	c := checkpoint{}
	if e := c.apply(Config{Binding: Binding{Exclude: []string{"22"}}}, &p, rows); e != nil {
		t.Fatal(e)
	}
	if c.Seq != 3 || len(p.WithdrawnChats) != 1 || p.WithdrawnChats[0] != "11" || len(p.Records) > 0 {
		t.Fatal(c, p)
	}
}
