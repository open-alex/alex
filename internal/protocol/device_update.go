package protocol

import (
	"encoding/binary"

	"github.com/open-alex/alex/internal/domain"
)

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

// StageProgram is negotiated by UpdateStream. Only the usual empty
// DeviceUpdate can commit. A new connection must negotiate a fresh stage
// even if the device still has a prefix of this exact compressed stream.
const MethodStageProgram = "hub.stage_program"
const CodeNeedFull = -32009
const DeltaBlock = 1024

type StageProgram struct {
	Target     domain.BootstrapTarget `json:"target"`
	FromCommit string                 `json:"from_commit"`
	Interrupt  bool                   `json:"interrupt,omitempty"`
	Size       int64                  `json:"size"`
	SHA256     string                 `json:"sha256"`
	Base       string                 `json:"base,omitempty"` // SHA-256 of the exact installed binary, empty for full zstd
}

type StageReply struct {
	OK     bool  `json:"ok"`
	Offset int64 `json:"offset"`
}

// Binary messages carry no paths or instructions. The RPC id identifies
// the receipt, the offset is in the compressed stream.
func ProgramFrame(id string, offset int64, block []byte) []byte {
	b := make([]byte, 0, 9+len(id)+len(block))
	b = binary.BigEndian.AppendUint64(b, uint64(offset))
	b = append(b, byte(len(id)))
	b = append(b, id...)
	return append(b, block...)
}

func ReadProgramFrame(b []byte) (id string, offset int64, block []byte) {
	if len(b) < 9 || b[8] == 0 || len(b) <= 9+int(b[8]) {
		return "", 0, nil
	}
	n := 9 + int(b[8])
	return string(b[9:n]), int64(binary.BigEndian.Uint64(b)), b[n:]
}
