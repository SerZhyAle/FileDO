//go:build windows

package main

import "slices"

// `X:` is the whole drive (FILEDO-1387). Windows reads it as the folder that is
// current on that drive, so with the prompt inside X:\sub a `copy X: <dst>` took
// that folder only and answered Done for the drive.

// wholeDriveVerbs take paths where a bare drive letter is the drive. The verbs
// that ask for a letter or take free text (vd, eject, write-text, find-text and
// the like) are not here: they read their own arguments.
var wholeDriveVerbs = map[string]bool{
	"copy": true, "fastcopy": true, "synccopy": true, "balanced": true, "maxcopy": true, "smartcopy": true, "safecopy": true,
	"device": true, "check": true, "compare": true, "check-duplicates": true, "rehash": true, "prune": true,
	"move": true, "offload": true, "mirror": true, "backup": true, "archive": true, "restore": true,
	"split": true, "combine": true, "touch": true, "mkdir": true, "attrib": true, "unblock": true,
}

// wholeDrives spells every bare `X:` as `X:\`. `X:name` keeps its Windows meaning.
func wholeDrives(verb string, args []string) []string {
	if !wholeDriveVerbs[verb] || !slices.ContainsFunc(args, isBareDrive) {
		return args
	}
	out := slices.Clone(args)
	for i, a := range out {
		if isBareDrive(a) {
			out[i] = deviceRootPath(a)
		}
	}
	return out
}

func isBareDrive(a string) bool { return len(a) == 2 && a[1] == ':' && isASCIILetter(a[:1]) }
