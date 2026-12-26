//go:build windows

package fileident

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

const markLimit = 64 * 1024

// DownloadMark is the Zone.Identifier stream. Only the zone is taken from it:
// its address lines are private and leave this file nowhere.
type DownloadMark struct {
	Present    bool   `json:"present"`
	ZoneID     *int   `json:"zoneId,omitempty"`
	Zone       string `json:"zone,omitempty"`
	Unverified string `json:"couldNotVerify,omitempty"`
}

// String is the card line, without its label.
func (m *DownloadMark) String() string {
	switch {
	case m.Unverified != "":
		return CouldNotVerify + " (" + m.Unverified + ")"
	case !m.Present:
		return "no download mark"
	}
	return "marked as downloaded, " + m.Zone
}

var zoneWords = []string{"this computer", "local intranet", "trusted sites", "the Internet", "restricted sites"}

// readMark returns nil for an unmarked file unless stateNone asks to say so.
func readMark(full string, stateNone bool) *DownloadMark {
	file, err := os.Open(full + ":Zone.Identifier")
	if err != nil {
		// A file system without streams answers "invalid name".
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, windows.ERROR_INVALID_NAME) {
			if stateNone {
				return &DownloadMark{}
			}
			return nil
		}
		return &DownloadMark{Unverified: reason(err)}
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, markLimit))
	if err != nil {
		return &DownloadMark{Present: true, Unverified: reason(err)}
	}
	id, ok := parseZone(decodeMark(data))
	if !ok {
		return &DownloadMark{Present: true, Unverified: "the mark names no zone"}
	}
	word := "zone " + strconv.Itoa(id)
	if id >= 0 && id < len(zoneWords) {
		word = "from " + zoneWords[id]
	}
	return &DownloadMark{Present: true, ZoneID: &id, Zone: word}
}

func decodeMark(data []byte) string {
	if len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE {
		u := make([]uint16, 0, len(data)/2)
		for i := 2; i+1 < len(data); i += 2 {
			u = append(u, uint16(data[i])|uint16(data[i+1])<<8)
		}
		return string(utf16.Decode(u))
	}
	return strings.TrimPrefix(string(data), "\ufeff")
}

func parseZone(text string) (int, bool) {
	inSection := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inSection = strings.EqualFold(line, "[ZoneTransfer]")
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if inSection && ok && strings.EqualFold(strings.TrimSpace(key), "ZoneId") {
			id, err := strconv.Atoi(strings.TrimSpace(value))
			return id, err == nil
		}
	}
	return 0, false
}
