package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"filedo/fsx"
)

// creationGuard is checkCreationProtectedPath for the many targets of one run.
// It refuses what that check refuses, but opens each protected folder once and
// each parent folder of the targets once, instead of some 800 look-ups for every
// file (FILEDO-1125, FILEDO-1148). It is for one goroutine and one run.
type creationGuard struct {
	protection wipeProtection
	parents    map[string]guardedParent
}

type guardedParent struct {
	id     PathIdentity
	inside string // why nothing may be written here, "" when it may
	ok     bool
}

// check judges path before a file or a folder of this name is written there.
// info is what os.Lstat says about path; nil: nothing is there.
//
// The short way needs a plain name: a missing one, or a regular file. Neither can
// be a volume root, a link or a protected folder under another name, so its place
// follows from its parent folder. Everything else takes the whole check.
func (g *creationGuard) check(path string, info os.FileInfo) error {
	if parent, leaf, ok := g.plain(path, info); ok {
		if parent.inside == "" && !g.protection.holdsProtected(filepath.Join(parent.id.Final, leaf)) {
			return nil
		}
	}
	return g.protection.checkCreationProtectedPath(path)
}

func (g *creationGuard) plain(path string, info os.FileInfo) (guardedParent, string, bool) {
	none := guardedParent{}
	if info != nil && (!info.Mode().IsRegular() || hasReparseAttribute(info)) {
		return none, "", false
	}
	dir, leaf := filepath.Split(filepath.Clean(path))
	// `~` may be a short name, `:` a stream; Windows drops trailing dots and spaces.
	if dir == "" || leaf == "" || leaf == "." || leaf == ".." || strings.ContainsAny(leaf, "~:") ||
		strings.TrimRight(leaf, " .") != leaf || wipeRootBySpelling(path) != "" {
		return none, "", false
	}
	if exe := runningFileDOExecutable(); exe != "" {
		if _, owned := installRuntimeSubdir(leaf, filepath.Base(exe)); owned {
			return none, "", false
		}
	}
	key := strings.ToLower(dir)
	parent, known := g.parents[key]
	if !known {
		if id, found, err := fsx.ResolveIdentity(dir); err == nil && found {
			parent = guardedParent{id: id, inside: g.protection.insideProtected(id, found), ok: true}
		}
		if g.parents == nil {
			g.parents = make(map[string]guardedParent)
		}
		g.parents[key] = parent
	}
	return parent, leaf, parent.ok
}

// holdsProtected reports whether a canonical path is a protected folder or lies
// above one. A protected folder that could not be resolved says yes, so the
// whole check decides.
func (protection *wipeProtection) holdsProtected(canon string) bool {
	protection.load()
	for _, pp := range protection.paths {
		if pp.resolveErr != nil || canonicalWithin(pp.resolved.Final, canon) {
			return true
		}
	}
	return false
}

// hasReparseAttribute sees every reparse tag; Mode hides the ones that hold data.
func hasReparseAttribute(info os.FileInfo) bool {
	d, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return !ok || d.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}
