// Package testprog writes the programs that tests start, and finds them a port.
package testprog

import (
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"sync/atomic"
	"syscall"
	"testing"
)

// WriteFile is os.WriteFile for a file that is started right after. Linux refuses
// to start one that anybody still has open for writing, with "text file busy". A
// process that another test starts at that moment has it open, because it inherits
// every open file until it runs its own program. So none is started meanwhile.
func WriteFile(name string, data []byte, mode os.FileMode) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(name, data, mode)
}

var nextPort = rand.Uint32N(20000) // other runs on this machine begin elsewhere

// Address is where a program that the test starts may listen, also after it was
// away for a while. A port the system hands out to whoever asks for any may be
// gone by then.
func Address(t testing.TB) string {
	t.Helper()
	for range 100 {
		address := fmt.Sprintf("127.0.0.1:%d", 10000+atomic.AddUint32(&nextPort, 1)%20000)
		if listener, err := net.Listen("tcp", address); err == nil {
			_ = listener.Close()
			return address
		}
	}
	t.Fatal("no free port")
	return ""
}
