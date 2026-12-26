//go:build windows

package main

import (
	"fmt"
	"strings"

	"filedo/fileident"
)

// recordPermissions answers `info --acl`: the owner and the permission entries
// of every path, in the order given. A path that cannot be read keeps its place
// with the reason, and the run does not end as a success.
func recordPermissions(paths []string) error {
	all := make([]fileident.Permissions, 0, len(paths))
	failed := 0
	for _, path := range paths {
		p, err := fileident.ReadEntries(path, longPathForAPI(path))
		if err != nil {
			failed++
		}
		all = append(all, p)
		if !jsonOutputMode {
			fmt.Println(strings.TrimRight(p.String(), "\n"))
		}
	}
	runSetData(map[string]interface{}{"acl": all})
	if failed > 0 {
		return exitClassf(2, "permissions could not be read for %d of %d path(s)", failed, len(paths))
	}
	return nil
}
