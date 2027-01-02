package node

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// earlierFilesWait is how long a sentence waits for files that came with the
// ones before it, all of them together.
const earlierFilesWait = 30 * time.Second

// steerFilesWait has to be over before the Hub gives up on an answer, see its
// steerFilesReply. Then it knows that the words are still to be sent.
const steerFilesWait = 20 * time.Second

var errNoFiles = errors.New("files not fetched")

// steer hands words to the running turn together with the files that came with
// them. Words without their files would be about something nobody can see.
func (d *Daemon) steer(ctx context.Context, ad protocol.HarnessAdapter, p protocol.SteerTurnParams) error {
	if len(p.Attachments) == 0 {
		return ad.Steer(ctx, p.SessionID, p.Prompt)
	}
	fetching, cancel := context.WithTimeout(ctx, steerFilesWait)
	defer cancel()
	with := protocol.DispatchCommandParams{SessionID: p.SessionID, Attachments: p.Attachments}
	files, dir, err := d.stageFiles(fetching, &with, steerFilesWait)
	if err != nil {
		return fmt.Errorf("%w: %w", errNoFiles, err)
	}
	d.mu.Lock()
	if a, ok := d.access[p.SessionID]; ok && dir != "" {
		a.roots = appendUniquePath(slices.Clone(a.roots), dir)
		d.access[p.SessionID] = a
	}
	d.mu.Unlock()
	return ad.Steer(ctx, p.SessionID, p.Prompt+with.LedgerBlock, files...)
}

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
	ready := staged[:0]
	for _, a := range staged {
		if ctx.Err() != nil {
			return nil, dir, ctx.Err()
		}
		if !modelImage(&a) {
			text := say.T("图片「%s」太大，缩小失败，本轮没有带上。需要时请缩小后重发。", a.Name)
			p.LedgerBlock += "\n" + text
			d.recordAndSend(ctx, p.SessionID, protocol.EventActivityNote, map[string]any{"kind": protocol.ActivityNotice, "text": text})
			continue
		}
		ready = append(ready, a)
	}
	return ready, dir, nil
}
