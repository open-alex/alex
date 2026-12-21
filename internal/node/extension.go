package node

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/coder/websocket"
	"github.com/open-alex/alex/internal/extension"
	"github.com/open-alex/alex/internal/protocol"
	"sync"
)

var installMu sync.Mutex

func stageExtension(dir string, s extension.Spec) error {
	installMu.Lock()
	defer installMu.Unlock()
	if !s.Valid() || s.Event != "Plugin" || dir == "" {
		return errors.New("invalid plugin")
	}
	pm, e := NewPluginManager(dir)
	if e != nil {
		return e
	}
	manifest := PluginManifest{ID: s.Name, Name: s.Name, Version: s.Digest()[:32], Restricted: true, Capabilities: []string{"text"}}
	if _, e = pm.Install(manifest, map[string][]byte{"main.star": []byte(s.Script)}); e != nil {
		return e
	}
	b, e := pm.ReadFile(s.Name, manifest.Version, "main.star")
	if e != nil || string(b) != s.Script {
		return errors.New("failed to verify plugin")
	}
	return nil
}
func (d *Daemon) serveExtension(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	var job extension.Job
	reply := protocol.WireMessage{ID: msg.ID}
	if json.Unmarshal(msg.Params, &job) == nil && stageExtension(d.cfg.NodeDir, job.Spec) == nil {
		if result, e := extension.Run(ctx, job); e == nil {
			reply.Result, _ = json.Marshal(result)
		}
	}
	if reply.Result == nil {
		reply.Error = &protocol.WireError{Code: -32001, Message: "plugin unavailable"}
	}
	_ = d.writeWire(ctx, c, reply)
}
