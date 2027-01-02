package protocol

import (
	"encoding/json"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// What becomes of something a device is at when its program ends. Whoever adds a request
// has to say it in Works, or the device does not take it.
const (
	WorkGoesOn   = "goes_on"  // a turn: it is cut off and goes on afterwards, if the owner agrees
	WorkAgain    = "again"    // it is cut off and whoever asked for it asks once more
	WorkFinishes = "finishes" // it is not cut off: the program ends after it
	WorkLooks    = "looks"    // it only reads, for a moment, and is not worth telling of
)

// KindTurn is the kind of a turn. Any other kind is the method that asked for the work.
const KindTurn = "turn"

// MethodNodeActivity brings all that a device is at whenever that changes. The same list
// comes with each registration and heartbeat.
const MethodNodeActivity = "node.activity"

// Requests whose answers other packages know how to give.
const (
	MethodExtension         = "node.extension"
	MethodMarket            = "node.market"
	MethodMarketRun         = "node.market.run"
	MethodConnector         = "node.connector"
	MethodCapability        = "node.discover_capabilities"
	MethodLarkArchive       = "node.feishuArchive"
	MethodLarkArchiveLookup = "node.openlarkLookup"
)

// Activity is one thing a device is at.
type Activity struct {
	Kind  string           `json:"kind"`
	Class string           `json:"class"`
	For   domain.SessionID `json:"for,omitempty"` // the session of a turn, or what a question was for
	Since time.Time        `json:"since"`
}

type NodeActivity struct {
	Activities []Activity `json:"activities"`
}

// Works says of every request that is carried out aside from the connection what class it is.
// Where that depends on what is asked, this is the careful answer and ClassOf has the exact one.
var Works = map[string]string{
	MethodAskOnce:            WorkAgain,
	MethodAnswerOutsider:     WorkAgain,
	MethodRepoScan:           WorkAgain,
	MethodRepositoryMap:      WorkAgain,
	MethodDeviceSessions:     WorkAgain,
	MethodSessionWords:       WorkAgain,
	MethodProjectJob:         WorkFinishes,
	MethodSpareRepo:          WorkFinishes,
	MethodProjectDir:         WorkFinishes,
	MethodRepositoryChange:   WorkFinishes,
	MethodTurnUndo:           WorkFinishes,
	MethodPutBack:            WorkFinishes,
	MethodDropCopy:           WorkFinishes,
	MethodNodeFSWrite:        WorkFinishes,
	MethodLeaveSession:       WorkFinishes,
	MethodLeaveOutsider:      WorkFinishes,
	MethodTerminalOpen:       WorkFinishes,
	MethodDesktopSet:         WorkFinishes,
	MethodBrowserTake:        WorkFinishes,
	MethodBrowserBring:       WorkFinishes,
	MethodMarket:             WorkFinishes,
	MethodMarketRun:          WorkFinishes,
	MethodConnector:          WorkFinishes,
	MethodTurnChanges:        WorkLooks,
	MethodExtension:          WorkLooks,
	MethodCapability:         WorkLooks,
	MethodLarkArchive:        WorkLooks,
	MethodLarkArchiveLookup:  WorkLooks,
	MethodSkillSource:        WorkLooks,
	MethodProjectProbe:       WorkLooks,
	MethodFindCommit:         WorkLooks,
	MethodCommitFacts:        WorkLooks,
	MethodFindCI:             WorkLooks,
	MethodTurnFile:           WorkLooks,
	MethodNodeFSRead:         WorkLooks,
	MethodNodeWorkdirInfo:    WorkLooks,
	MethodConsents:           WorkLooks,
	MethodBrowserSources:     WorkLooks,
	MethodBrowserSites:       WorkLooks,
	MethodBrowserKey:         WorkLooks,
	MethodHisLogins:          WorkLooks,
	MethodNodeRefreshCatalog: WorkLooks,
}

// ClassOf is the class of one request.
func ClassOf(method string, params json.RawMessage) string {
	var q struct {
		Step   string `json:"step"`
		Do     string `json:"do"`
		Action string `json:"Action"`
		Make   bool   `json:"make"`
		Undo   bool   `json:"undo"`
		Opens  *bool  `json:"everything"`
	}
	_ = json.Unmarshal(params, &q)
	switch {
	case method == MethodProjectJob, method == MethodAnswerOutsider:
		return WorkLooks // these begin the work or ask after it, and the device lists that by itself
	case method == MethodSpareRepo && (q.Step == SpareUpdate || q.Step == SparePack || q.Step == SpareRead || q.Step == SpareWrite),
		method == MethodMarket && (q.Action == "browse" || q.Action == "preview"):
		return WorkAgain
	case method == MethodProjectDir && !q.Make && !q.Undo && q.Opens == nil,
		method == MethodRepositoryChange && (q.Do == RepositoryLook || q.Do == RepositoryBranches):
		return WorkLooks
	}
	return Works[method]
}
