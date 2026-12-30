package protocol

// MethodSpareRepo keeps a repository of the owner's ready on a device that is not
// its own, gives each conversation a directory of it there, and takes the commits
// from one device to another.
const MethodSpareRepo = "hub.spare_repository"

// SparePiece is how much of a pack goes over the wire at once.
const SparePiece = 4 << 20

const (
	SpareUpdate = "update" // fetch the branch, from the remote or from the pack Token
	SpareOpen   = "open"   // a directory of its own for Key
	SpareResume = "resume" // fetch the task branch and open only at Have
	SpareSync   = "sync"   // publish only a verified private task ref
	SparePack   = "pack"   // the commits of Dir that the other side does not have
	SpareRead   = "read"
	SpareWrite  = "write"
	SpareTake   = "take" // put the commits of a pack into Dir under Branch
	SpareClose  = "close"
)

type SpareRepoRequest struct {
	Step   string `json:"step"`
	ID     string `json:"id,omitempty"`     // of the repository
	Name   string `json:"name,omitempty"`   // of its directory
	Remote string `json:"remote,omitempty"` // host and path, as in RepositoryIdentity
	Branch string `json:"branch,omitempty"` // empty for the usual one of the remote
	Key    string `json:"key,omitempty"`
	Dir    string `json:"dir,omitempty"`
	Base   string `json:"base,omitempty"`  // first commit of this task
	Quick  bool   `json:"quick,omitempty"` // bound a new task’s refresh on the device too
	Tip    bool   `json:"tip,omitempty"`   // with pack: what Branch is at and not what is checked out
	Have   string `json:"have,omitempty"`  // a commit the other side has; with close: the one that has been brought away
	Token  string `json:"token,omitempty"`
	Ref    string `json:"ref,omitempty"` // what the commit is called in the pack
	Offset int64  `json:"offset,omitempty"`
	Data   []byte `json:"data,omitempty"`
}

type SpareRepoResult struct {
	Verified string `json:"verified,omitempty"` // independent remote read after sync
	Problem  string `json:"problem,omitempty"`
	Head     string `json:"head,omitempty"`
	Dir      string `json:"dir,omitempty"`
	Token    string `json:"token,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Size     int64  `json:"size,omitempty"`
	Commits  int    `json:"commits,omitempty"`
	Dirty    int    `json:"dirty,omitempty"` // files that are not committed
	Data     []byte `json:"data,omitempty"`
	Kept     bool   `json:"kept,omitempty"` // close left it, for there is work in it
}
