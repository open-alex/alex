package node

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"syscall"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/protocol"
)

// ErrRestart ends Run when the owner had this program restarted from the page.
var ErrRestart = errors.New("restart as the owner asked")

// mayEnd tells whether this program may end now, to be replaced or restarted. interrupt is
// the owner's consent to cut off turns. Nobody goes on with any other work. Callers hold mu.
func (d *Daemon) mayEnd(interrupt bool) error {
	switch {
	case interrupt && d.jobs.others() > 0:
		return errJobsRunning
	case d.closed || !interrupt && (len(d.access) > 0 || len(d.activeCommands) > 0 || d.jobs.active.Load() > 0):
		return errBusyUpdating
	}
	return nil
}

// whyNotEnd is the code that goes with an error of mayEnd, or 0 for any other.
func whyNotEnd(err error) int {
	switch {
	case errors.Is(err, errJobsRunning):
		return protocol.CodeInUse
	case errors.Is(err, errBusyUpdating):
		return protocol.CodeBusy
	}
	return 0
}

// receiveRestart is called by the reader, so nothing new begins before the program ends.
func (d *Daemon) receiveRestart(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) error {
	var q protocol.DeviceRestart
	if msg.ID == "" || json.Unmarshal(msg.Params, &q) != nil {
		return d.report(ctx, c, msg.ID, errors.New("invalid restart"))
	}
	if q.Interrupt {
		d.jobs.settle(ctx)
	}
	d.mu.Lock()
	err := d.mayEnd(q.Interrupt)
	if d.cfg.InHub || d.conn != c || d.nodeID == "" {
		err = errors.New("only a device program of its own can be restarted")
	}
	if err == nil {
		d.closed = true
	}
	d.mu.Unlock()
	if code := whyNotEnd(err); code != 0 {
		return d.writeWire(ctx, c, protocol.WireMessage{ID: msg.ID, Error: wireError(code, err)})
	}
	reply := d.report(ctx, c, msg.ID, err)
	if err == nil {
		return ErrRestart
	}
	return reply
}

// Restart is called only by the standalone node after a clean close. It keeps the process
// and so whatever watches over it.
func Restart(exe, folder string, args, env []string) error {
	args, env = again(folder, args, env)
	return syscall.Exec(exe, args, env)
}

// again is how a device program is started that has its credentials on disk by now. The code
// it was paired with is used up, and a token has no business among the arguments of a
// process. folder says which device it is, should that have gone with the token.
func again(folder string, args, env []string) (_, _ []string) {
	var out []string
	named := false
	for i := 0; i < len(args); i++ {
		name, _, joined := strings.Cut(strings.TrimPrefix(args[i], "-"), "=")
		if strings.HasPrefix(args[i], "-") && slices.Contains([]string{"pair-token", "-pair-token", "token", "-token"}, name) {
			if !joined {
				i++
			}
			continue
		}
		out = append(out, args[i])
		if args[i] == "up" && !named { // whatever the owner said himself comes later, and counts
			out, named = append(out, "--node-id", folder), true
		}
	}
	return out, slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return strings.HasPrefix(kv, "ALEX_PAIR_TOKEN=") })
}
