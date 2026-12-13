//go:build darwin && cgo

package hostinfo

/*
#include <mach/mach.h>
#include <mach/mach_vm.h>
#include <mach-o/ldsyms.h>
#include <stdint.h>
#include <sys/mman.h>
#include <unistd.h>

// Compare live mappings only. The short object_id, pathname, UUID and signature
// cannot identify a complete executable. Reject submaps and nonzero slice offsets.
#if defined(VM_REGION_SUBMAP_INFO_V2_COUNT_64)
static uint64_t file_object(const void *ptr, vm_prot_t required) {
    mach_vm_address_t start = (mach_vm_address_t)(uintptr_t)ptr;
    mach_vm_size_t size = 0;
    natural_t depth = 0;
    vm_region_submap_info_data_64_t info = {0};
    mach_msg_type_number_t count = VM_REGION_SUBMAP_INFO_COUNT_64;
    kern_return_t rc = mach_vm_region_recurse(mach_task_self(), &start, &size,
        &depth, (vm_region_recurse_info_t)&info, &count);
    if (rc != KERN_SUCCESS || count < VM_REGION_SUBMAP_INFO_V2_COUNT_64 ||
        start != (uintptr_t)ptr || size < sizeof(_mh_execute_header) ||
        info.is_submap || !info.external_pager || info.offset != 0 ||
        (info.protection & required) != required || (info.protection & VM_PROT_WRITE))
        return 0;
    return info.object_id_full;
}
#endif

static int same_main_image(int fd) {
#if defined(VM_REGION_SUBMAP_INFO_V2_COUNT_64)
    if (_mh_execute_header.filetype != MH_EXECUTE) return 0;
    size_t size = (size_t)getpagesize();
    void *view = mmap(NULL, size, PROT_READ, MAP_PRIVATE, fd, 0);
    if (view == MAP_FAILED) return 0;
    uint64_t live = file_object(&_mh_execute_header, VM_PROT_READ | VM_PROT_EXECUTE);
    uint64_t candidate = file_object(view, VM_PROT_READ);
    return munmap(view, size) == 0 && live != 0 && live == candidate;
#else
    return 0;
#endif
}
*/
import "C"

import (
	"os"
	"path/filepath"
)

// The path is only a locator. Keep the same descriptor through validation and hashing.
func processDigest() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	return candidateDigest(path)
}

func candidateDigest(path string) (digest string) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return ""
	}
	defer func() {
		if err := root.Close(); err != nil {
			digest = ""
		}
	}()
	f, err := root.Open(filepath.Base(path))
	if err != nil {
		return ""
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < int64(os.Getpagesize()) || C.same_main_image(C.int(f.Fd())) != 1 {
		if closeErr := f.Close(); closeErr != nil {
			return ""
		}
		return ""
	}
	return imageDigest(f)
}
