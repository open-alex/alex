package protocol

import (
	"context"
	"iter"
	"slices"
	"strings"
)

const (
	UserDMTool         = "alex_im_user_dm"
	UserAuthTool       = "alex_im_user_auth"
	PrivateImageTool   = "alex_im_send_image"
	OwnerRequestTool   = "alex_owner_request"
	GoToRepositoryTool = "alex_go_to_repository"
	DeviceSessionsTool = "alex_device_sessions"
	FileThreadsTool    = "alex_file_threads"
)

// BuiltinCall is implemented by one already authorized call in the Hub. A
// method expression binds a declaration to its handler without importing the
// Hub here. Missing implementations are compile errors.
type BuiltinCall interface {
	AskChoice(context.Context) (any, error)
	DeskInbox(context.Context) (any, error)
	DeskNote(context.Context) (any, error)
	DeskPass(context.Context) (any, error)
	DeskSettle(context.Context) (any, error)
	DeskStart(context.Context) (any, error)
	DeskStop(context.Context) (any, error)
	DeskTask(context.Context) (any, error)
	DeviceList(context.Context) (any, error)
	DeviceSessions(context.Context) (any, error)
	FileThreads(context.Context) (any, error)
	Extension(context.Context) (any, error)
	GoToRepository(context.Context) (any, error)
	History(context.Context) (any, error)
	UserAuth(context.Context) (any, error)
	UserDM(context.Context) (any, error)
	PrivateImage(context.Context) (any, error)
	IM(context.Context) (any, error)
	KBForget(context.Context) (any, error)
	KBLinks(context.Context) (any, error)
	KBRead(context.Context) (any, error)
	KBSearch(context.Context) (any, error)
	KBWrite(context.Context) (any, error)
	Meet(context.Context) (any, error)
	MissionRevise(context.Context) (any, error)
	MissionStatus(context.Context) (any, error)
	OwnerRequest(context.Context) (any, error)
	Ping(context.Context) (any, error)
	Plan(context.Context) (any, error)
	Product(context.Context) (any, error)
	Project(context.Context) (any, error)
	ReadFileScoped(context.Context) (any, error)
	SecretList(context.Context) (any, error)
	SecretUse(context.Context) (any, error)
	SessionSend(context.Context) (any, error)
	TaskUpdate(context.Context) (any, error)
	ThreadList(context.Context) (any, error)
	ThreadSearch(context.Context) (any, error)
	WorktreeInfo(context.Context) (any, error)
	WriteFileScoped(context.Context) (any, error)
}

type toolOffer uint8

const (
	ordinary toolOffer = iota + 1
	DeskOnly
	onlyNamed // excluded from ordinary conversations, even at the desk
	legacy    // accepted for old sessions, never advertised
)

type toolLoad uint8

const (
	onDemand toolLoad = iota + 1
	always
)

type ToolAudience uint8

const (
	ToolReader ToolAudience = iota + 1
	ToolOwner
	GoalOwner
	TaskOwner
	ToolSpeaker
	ToolAnyone
)

// Outside the owner's trust domain, only explicit public reads are allowed.
// The separate group path requires a picked capability on every call.
type outsideAccess uint8

const (
	outsideRead     outsideAccess = iota + 1
	outsideDisabled               // preserve the specific refusal for cross-session writes
)

// GroupCall has no access to the owner's handlers. A group tool must
// explicitly bind its restricted implementation as well as its capability.
type GroupCall interface {
	KBSearch(context.Context) (any, error)
	KBRead(context.Context) (any, error)
	ExtensionList(context.Context) (any, error)
	ExtensionCall(context.Context) (any, error)
}

type GroupCapability uint8

const (
	GroupKnowledge GroupCapability = iota + 1
	GroupService
)

type planException uint8

const (
	PlanQuestion planException = iota + 1
	PlanOwnerRequest
)

// Builtin holds the immutable part of a declaration. Callers receive copies
// so changing a manifest or a binding cannot affect gateway decisions.
type Builtin struct {
	Name               string
	Tier               ToolTier
	DefaultAction      ToolAction
	RequiresScopeCheck bool
	Offer              toolOffer
	Load               toolLoad
	Who                ToolAudience
	Why                string // required for ToolAnyone
	Outside            outsideAccess
	Group              GroupCapability
	RunGroup           func(GroupCall, context.Context) (any, error)
	Plan               planException
	Project            bool
	ExtensionCall      bool
	Label              ToolLabel
	Run                func(BuiltinCall, context.Context) (any, error)
}

type declaration struct {
	Builtin
	Description string
	InputSchema map[string]any
}

var bindings, byName = func() ([]Builtin, map[string]Builtin) {
	var all []Builtin
	index := make(map[string]Builtin)
	for _, d := range declarations() {
		all = append(all, d.Builtin)
		index[d.Name] = d.Builtin
	}
	return all, index
}()

// Builtins yields bindings in declaration order, including the order used
// for group capabilities. MCP manifests have their own wire ordering.
func Builtins() iter.Seq2[int, Builtin] { return slices.All(bindings) }

func LookupBuiltin(name string) (Builtin, bool) {
	b, ok := byName[name]
	return b, ok
}

func (b Builtin) policy() ToolPolicy {
	return ToolPolicy{Name: b.Name, Tier: b.Tier, DefaultAction: b.DefaultAction, RequiresScopeCheck: b.RequiresScopeCheck}
}

func (d declaration) manifest() ToolPolicy {
	p := d.policy()
	p.Description, p.InputSchema = d.Description, d.InputSchema
	if d.Load == always {
		p.Meta = map[string]any{"anthropic/alwaysLoad": true}
	}
	// Claude consults this hint before asking the gateway in plan mode.
	// The old question alias was never advertised with a hint.
	if d.Tier == TierRead || d.Plan != 0 && d.Offer != legacy {
		p.Annotations = map[string]any{"readOnlyHint": true}
	}
	return p
}

func offeredTools(offer toolOffer) []ToolPolicy {
	var tools []ToolPolicy
	for _, d := range declarations() {
		if d.Offer == offer {
			tools = append(tools, d.manifest())
		}
	}
	return tools
}

// RegisteredMCPTools is sorted for a stable prompt prefix.
func RegisteredMCPTools() []ToolPolicy {
	tools := offeredTools(ordinary)
	slices.SortFunc(tools, func(a, b ToolPolicy) int { return strings.Compare(a.Name, b.Name) })
	return tools
}

func DeskTools() []ToolPolicy    { return offeredTools(DeskOnly) }
func HistoryTools() []ToolPolicy { return offeredTools(onlyNamed) }
func formerTools() []ToolPolicy  { return offeredTools(legacy) }

func DefaultToolPolicies() map[string]ToolPolicy {
	out := make(map[string]ToolPolicy, len(bindings))
	for _, d := range declarations() {
		out[d.Name] = d.manifest()
	}
	return out
}
