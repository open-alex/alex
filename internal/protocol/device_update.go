package protocol

import "github.com/open-alex/alex/internal/domain"

// MethodDeviceUpdate never carries a command, URL, argument list or file
// name. Blocks are scoped to the authenticated connection. A final empty
// block commits a completely received and independently verified program.
const MethodDeviceUpdate = "hub.update_program"

// UpdateRejected begins what a device says that does not take a program. The
// cause follows it. Devices from before that say nothing more.
const UpdateRejected = "device rejected the update"

const UpdateBlockSize = 1 << 20
const MaxProgramSize = 256 << 20

type DeviceUpdate struct {
	Target     domain.BootstrapTarget `json:"target"`
	FromCommit string                 `json:"from_commit"`
	Offset     int64                  `json:"offset"`
	Block      []byte                 `json:"block,omitempty"`
	Cancel     bool                   `json:"cancel,omitempty"`
	// Interrupt says that the owner agreed to cut off the turns that run there. It is only
	// sent to a device that registered with UpdateInterrupts. Any other work
	// still refuses it, with CodeInUse.
	Interrupt bool `json:"interrupt,omitempty"`
}
