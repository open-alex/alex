package hub

import (
	"errors"

	"github.com/open-alex/alex/internal/capability"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// Requests added after 3.0.0. A device ignores the ones it does not know, so
// silence is all the Hub gets. managed_version came with the first of them: a
// device that does not report it knows none.
var addedLater = []string{
	protocol.MethodTerminalOpen, protocol.MethodLeaveSession,
	protocol.MethodSkillSource, protocol.MethodRepoScan, protocol.MethodRepositoryMap, capability.Method,
	protocol.MethodAskOnce, protocol.MethodAnswerOutsider, protocol.MethodLeaveOutsider, protocol.MethodHisLogins, protocol.MethodTurnChanges, protocol.MethodTurnFile, protocol.MethodTurnUndo, protocol.MethodPutBack, protocol.MethodDropCopy, protocol.MethodFindCommit, protocol.MethodFindCI, protocol.MethodDeviceSessions, protocol.MethodCommitFacts, protocol.MethodSpareRepo, protocol.MethodRepositoryChange, protocol.MethodBrowserSources, protocol.MethodBrowserSites, protocol.MethodBrowserKey, protocol.MethodBrowserTake, protocol.MethodBrowserBring, protocol.MethodDesktopSet, protocol.MethodConsents,
}

// Shown to the owner as it is.
var errOldDevice = say.Errorf("这台设备上的 Alex 版本太旧，更新后再试")

// reasonOr names an old device and otherwise keeps the caller's own text.
func reasonOr(err error, text string) string {
	if errors.Is(err, errOldDevice) {
		return err.Error()
	}
	return text
}
