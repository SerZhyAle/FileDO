package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"filedo/statedir"
)

// Every FileDO start looks for run cards whose process is gone. A finished card
// never changes again, so a start remembers the finished ones it has read and
// later starts leave them closed: opening 200 of them cost each call, a plain
// listing too, 5-20 ms (FILEDO-1144).
//
// The file is a cache in the state root. It lies beside the card folder, not in
// it, because the window programs read every .json there as a card. A missing,
// damaged or outdated file only means the cards are read again.

const (
	seenRunCardsName = "run-cards-seen.list"
	// Then one line for a card: size, change time, end time, file name. Reading 200
	// of them as JSON took 0.5 ms of every start (FILEDO-1182).
	seenRunCardsHeader = "filedo run cards seen 1"
)

// seenRunCard is one finished card as the folder listing showed it when it was read.
type seenRunCard struct {
	Size       int64
	ModTime    int64 // Unix nanoseconds
	FinishedAt int64 // Unix seconds; decides when the card expires
}

func newSeenRunCard(info fs.FileInfo, finishedAt time.Time) seenRunCard {
	return seenRunCard{Size: info.Size(), ModTime: info.ModTime().UnixNano(), FinishedAt: finishedAt.Unix()}
}

func (s seenRunCard) matches(info fs.FileInfo) bool {
	return s.Size == info.Size() && s.ModTime == info.ModTime().UnixNano()
}

func loadSeenRunCards() map[string]seenRunCard {
	root, err := statedir.Dir()
	if err != nil {
		return nil
	}
	data, err := statedir.ReadFile(filepath.Join(root, seenRunCardsName))
	if err != nil {
		return nil
	}
	lines := strings.Split(string(data), "\n")
	if lines[0] != seenRunCardsHeader {
		return nil
	}
	cards := make(map[string]seenRunCard, len(lines))
	for _, line := range lines[1:] {
		f := strings.SplitN(line, " ", 4)
		if len(f) != 4 {
			continue
		}
		size, serr := strconv.ParseInt(f[0], 10, 64)
		mod, merr := strconv.ParseInt(f[1], 10, 64)
		finished, ferr := strconv.ParseInt(f[2], 10, 64)
		if serr == nil && merr == nil && ferr == nil {
			cards[f[3]] = seenRunCard{Size: size, ModTime: mod, FinishedAt: finished}
		}
	}
	return cards
}

func saveSeenRunCards(cards map[string]seenRunCard) {
	root, err := statedir.Dir()
	if err != nil {
		return
	}
	b := []byte(seenRunCardsHeader + "\n")
	for name, c := range cards {
		b = fmt.Appendf(b, "%d %d %d %s\n", c.Size, c.ModTime, c.FinishedAt, name)
	}
	if statedir.WriteFileAtomicUnsynced(filepath.Join(root, seenRunCardsName), b, 0o600) == nil {
		_ = os.Remove(filepath.Join(root, "run-cards-seen.json")) // the form of 2612231643
	}
}
