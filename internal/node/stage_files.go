package node

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// earlierFilesWait is how long a sentence waits for files that came with the
// ones before it, all of them together.
const earlierFilesWait = 30 * time.Second

// stageFiles brings the files of a turn here. Without one that came with this
// very sentence there is nothing to begin with. Of the earlier ones it takes
// what it can get, and tells the owner and the executor about the rest: a file
// that is gone must not keep the conversation from going on.
func (d *Daemon) stageFiles(ctx context.Context, p *protocol.DispatchCommandParams, wait time.Duration) ([]protocol.StagedAttachment, string, error) {
	d.mu.Lock()
	nodeID := d.cfg.NodeID
	d.mu.Unlock()
	stage := func(ctx context.Context, refs ...protocol.AttachmentRef) ([]protocol.StagedAttachment, string, error) {
		return stageAttachments(ctx, d.cfg.HubWSURL, d.cfg.NodeDir, nodeID, d.cfg.NodeName, d.cfg.BearerToken, p.SessionID, refs)
	}
	earlier := func(a protocol.AttachmentRef) bool { return a.Earlier }
	staged, dir, err := stage(ctx, slices.DeleteFunc(slices.Clone(p.Attachments), earlier)...)
	if err != nil {
		return nil, dir, err
	}
	in, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var missing []string
	for _, ref := range p.Attachments {
		if !ref.Earlier {
			continue
		}
		one, at, err := stage(in, ref)
		if ctx.Err() != nil { // the turn was stopped
			return nil, dir, ctx.Err()
		}
		if err != nil {
			Log.Printf("%q did not get the earlier file %s: %v", d.cfg.NodeName, ref.ID, err)
			missing = append(missing, ref.Name)
			continue
		}
		staged, dir = append(staged, one...), at
	}
	if len(missing) > 0 {
		names := strings.Join(missing, "、")
		p.LedgerBlock += "\n之前的附件 " + names + " 没有取到，这次没有给你。需要它时请用户重新发一次，不要去找。"
		d.recordAndSend(ctx, p.SessionID, protocol.EventActivityNote, map[string]any{"kind": protocol.ActivityUnfetched, "text": names})
	}
	return staged, dir, nil
}
