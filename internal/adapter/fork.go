package adapter

import (
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// notForked has a turn begin with a note of what was said, now that its executor
// could not open the session it was to be forked from, and tells the owner.
func notForked(req *protocol.AdapterStartRequest) protocol.AdapterEvent {
	req.LedgerBlock, req.Fork = req.Fork.Afresh(req.LedgerBlock), nil
	return protocol.AdapterEvent{SessionID: req.SessionID, Kind: "activity", ToolKind: protocol.ActivityNotice, Text: say.T("原会话没有打开，改用记录接着做。")}
}
