package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// memoryFloor is the least memory a run may be allowed to use. The Go runtime
// cannot report that memory ran out: it ends the process with a dump and exit
// code 2, which here means "incomplete" (FILEDO-0998). About 33 MB are taken
// before the first line of this program runs, and a copy, an archive or a
// checksum needs up to 60 MB in all.
const memoryFloor = 64 << 20

// refuseTooLittleMemory ends a run that its starter has limited to less memory
// than FileDO needs, before anything is touched.
func refuseTooLittleMemory(args []string) (exitCode int, refused bool) {
	limit := processMemoryLimit()
	if limit == 0 || limit >= memoryFloor {
		return 0, false
	}
	msg := fmt.Sprintf("FileDO needs at least %d MB of memory, and the program that started it allows only %d MB; nothing was done", memoryFloor>>20, limit>>20)
	hint := "Raise the memory limit of the job or container that starts FileDO."
	for _, a := range args {
		if strings.EqualFold(a, "--json") {
			line, _ := json.Marshal(map[string]interface{}{
				"schemaVersion": 1, "status": "not-proven", "verdict": "Not proven", "exitCode": 13,
				"reason": "no-space", "message": msg, "next": map[string]string{"hint": hint},
			})
			fmt.Println(string(line))
			return 13, true
		}
	}
	fmt.Fprintf(os.Stderr, "Error: %s.\n%s\n", msg, hint)
	return 13, true
}

// processMemoryLimit is the limit the job of this process sets, or 0.
func processMemoryLimit() uint64 {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	err := windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
	if err != nil {
		return 0 // not in a job
	}
	var limit uint64
	if info.BasicLimitInformation.LimitFlags&windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY != 0 {
		limit = uint64(info.ProcessMemoryLimit)
	}
	if info.BasicLimitInformation.LimitFlags&windows.JOB_OBJECT_LIMIT_JOB_MEMORY != 0 {
		if job := uint64(info.JobMemoryLimit); limit == 0 || job < limit {
			limit = job
		}
	}
	return limit
}
