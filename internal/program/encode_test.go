package program

import (
	"bytes"
	"encoding/binary"
	"math/rand/v2"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

func TestDeltaFindsShiftAfterChangedPrefix(t *testing.T) {
	const block = protocol.DeltaBlock
	old := make([]byte, block*2)
	rng := rand.New(rand.NewPCG(23, 7))
	for i := range old {
		old[i] = byte(rng.Uint32())
	}
	next := bytes.Clone(old[block:])
	clear(next[:block/2])
	var record bytes.Buffer
	if err := delta(t.Context(), &record, next, old); err != nil {
		t.Fatal(err)
	}
	if record.Len() != block+4 || binary.LittleEndian.Uint32(record.Bytes()) != block {
		t.Fatal("the changed prefix hid the shifted block")
	}
	if !bytes.Equal(record.Bytes()[4+block/2:], make([]byte, block/2)) {
		t.Fatal("unchanged tail encoded literally")
	}
}
