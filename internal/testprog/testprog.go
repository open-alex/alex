// Package testprog writes the programs that tests start.
package testprog

import (
	"os"
	"syscall"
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
