//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"filedo/supervise"
)

// isRunInternal matches the detached supervisor's command line, "filedo run _supervise <run-id>"
// (supervise.StartDetached writes it).
func isRunInternal(args []string) bool {
	return len(args) == 4 && strings.EqualFold(args[1], "run") && args[2] == supervise.InternalWord
}

// runInternalMain supervises one recorded run. Nobody watches this process: what happened goes into the run record.
func runInternalMain(args []string) int {
	id, err := strconv.Atoi(args[0])
	if err == nil {
		err = supervise.Supervise(context.Background(), id)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "run supervisor:", err)
		return 1
	}
	return 0
}
