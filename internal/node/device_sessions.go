package node

import (
	"context"
	"time"

	"github.com/open-alex/alex/internal/history"
	"github.com/open-alex/alex/internal/say"
)

// deviceSessions lists the conversations in the coding tools of this device. What
// was said in them stays here.
func (d *Daemon) deviceSessions(ctx context.Context) func(struct{}) (any, error) {
	return func(struct{}) (any, error) {
		if !d.indexing.TryLock() {
			return nil, say.Errorf("这台设备正在扫描，请稍等")
		}
		defer d.indexing.Unlock()
		ctx, stop := context.WithTimeout(ctx, 50*time.Second)
		defer stop()
		return history.Index(ctx), nil
	}
}
