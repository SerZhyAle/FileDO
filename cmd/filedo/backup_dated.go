package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"filedo/fsx"
)

// Dated `backup` names and their same-minute collision suffix
// (CLI-EVENT-STREAM 0.25 item Z, FILEDO-1018): the first copy of a clock minute
// is `<stem>-<yyMMddHHmm><ext>` (number 1), further copies are
// `<stem>-<yyMMddHHmm>-<K><ext>` with K in 2..999. A file is never replaced.

const backupDatedMaxSeq = 999

// backupDated is the slot a run with an automatic dated name holds.
type backupDated struct {
	dir  string
	stem string
	now  time.Time
	seq  int
	// exts are the names that must all be free for a slot to be free: a sealed
	// run with keep-zip publishes a pair under one base name.
	exts []string
}

func backupDatedName(stem string, at time.Time, seq int, ext string) string {
	name := backupKeepName(stem, at, "")
	if seq > 1 {
		name += "-" + strconv.Itoa(seq)
	}
	return name + ext
}

func (d *backupDated) path(seq int, ext string) string {
	return filepath.Join(d.dir, backupDatedName(d.stem, d.now, seq, ext))
}

// backupDatedSuffix splits a valid `-<K>` suffix off body; without one the
// number is 1. K is 2..999 written without a leading zero.
func backupDatedSuffix(body string) (string, int) {
	i := strings.LastIndexByte(body, '-')
	if i < 0 {
		return body, 1
	}
	tail := body[i+1:]
	if len(tail) < 1 || len(tail) > 3 || tail[0] < '1' || tail[0] > '9' {
		return body, 1
	}
	n, err := strconv.Atoi(tail)
	if err != nil || n < 2 {
		return body, 1
	}
	return body[:i], n
}

// free returns the first free number at or after from. Anything standing at a
// candidate path (file, folder or link) occupies it.
func (d *backupDated) free(from int) (int, error) {
	for seq := from; seq <= backupDatedMaxSeq; seq++ {
		taken := false
		for _, ext := range d.exts {
			name := backupDatedName(d.stem, d.now, seq, ext)
			if seq > 1 && len(utf16.Encode([]rune(name))) > 255 {
				return 0, backupDestinationRefused("the next free name %s is longer than 255 characters; name another destination with to", name)
			}
			_, err := os.Lstat(filepath.Join(d.dir, name))
			if err == nil {
				taken = true
				break
			}
			if !errors.Is(err, os.ErrNotExist) {
				return 0, err
			}
		}
		if !taken {
			return seq, nil
		}
	}
	return 0, backupDestinationRefused("every name of this minute up to %s is taken; a backup never replaces a file - wait a minute or name another destination or stem",
		d.path(backupDatedMaxSeq, d.exts[0]))
}

// backupDatedMove is one verified partial waiting for its final name.
type backupDatedMove struct{ partial, ext string }

// publish renames the partials into the held slot with no replacement. When a
// name was taken meanwhile it advances to the next free number; d.seq is the
// number that won. On any failure the partials are removed.
func (d *backupDated) publish(moves ...backupDatedMove) (err error) {
	defer func() {
		if err != nil {
			for _, m := range moves {
				os.Remove(m.partial)
			}
		}
	}()
	for seq := d.seq; ; {
		done := 0
		var rerr error
		for _, m := range moves {
			if rerr = renameNoReplaceWithLockRetry(nil, m.partial, d.path(seq, m.ext)); rerr != nil {
				break
			}
			done++
		}
		if rerr == nil {
			d.seq = seq
			return nil
		}
		_, serr := os.Lstat(d.path(seq, moves[done].ext))
		for i := 0; i < done; i++ {
			if berr := fsx.RenameNoReplace(d.path(seq, moves[i].ext), moves[i].partial); berr != nil {
				return errors.Join(rerr, berr)
			}
		}
		if serr != nil {
			return rerr
		}
		if seq, err = d.free(seq + 1); err != nil {
			return err
		}
	}
}
