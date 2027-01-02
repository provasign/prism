//go:build darwin && cgo

package budget

/*
#include <sys/resource.h>
#include <libproc.h>
#include <errno.h>
static int memory_usage(int pid, unsigned long long *rss, unsigned long long *footprint) {
    struct rusage_info_v2 info = {0};
    if (proc_pid_rusage(pid, RUSAGE_INFO_V2, (rusage_info_t *)&info) != 0)
        return errno ? errno : EIO;
    *rss = info.ri_resident_size;
    *footprint = info.ri_phys_footprint;
    return 0;
}
*/
import "C"
import "syscall"

func process(pid int) (usage, error) {
	var rss, footprint C.ulonglong
	if e := C.memory_usage(C.int(pid), &rss, &footprint); e != 0 {
		return usage{}, syscall.Errno(e)
	}
	return usage{uint64(rss), max(uint64(rss), uint64(footprint))}, nil
}
