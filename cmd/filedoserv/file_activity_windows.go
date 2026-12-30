//go:build windows

package main

import (
	"container/list"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"filedo/servwire"
)

const (
	fileActivityMaxPaths           = 4096
	fileActivityMaxSessionsPerPath = 8
	fileActivityTTL                = 30 * time.Minute
	fileActivitySweepEvery         = time.Minute
)

type fileActivityRecord struct {
	session string
	program string
	action  string
	version string
	at      time.Time
}

type fileActivityEntry struct {
	key      string
	sessions []fileActivityRecord
}

// fileActivityStore holds volatile, purely in-memory cross-session file
// activity hints. It never writes to disk or logs.
type fileActivityStore struct {
	mu          sync.Mutex
	now         func() time.Time
	maxPaths    int
	maxSessions int
	ttl         time.Duration
	entries     map[string]*list.Element
	order       *list.List // front = most recently touched, back = oldest touched
	lastSweep   time.Time
}

func newFileActivityStore(now func() time.Time) *fileActivityStore {
	if now == nil {
		now = time.Now
	}
	return &fileActivityStore{
		now:         now,
		maxPaths:    fileActivityMaxPaths,
		maxSessions: fileActivityMaxSessionsPerPath,
		ttl:         fileActivityTTL,
		entries:     make(map[string]*list.Element),
		order:       list.New(),
	}
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func hasADSSuffix(p string) bool {
	if len(p) >= 2 && p[1] == ':' && isASCIIAlpha(p[0]) {
		return strings.IndexByte(p[2:], ':') >= 0
	}
	return strings.IndexByte(p, ':') >= 0
}

// canonicalActivityPath normalizes Windows paths for hint matching and skips
// alternate data stream (ADS) paths.
func canonicalActivityPath(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" {
		return "", false
	}
	if len(raw) >= 8 && strings.EqualFold(raw[:8], `\\?\UNC\`) {
		raw = `\\` + raw[8:]
	} else if p, ok := strings.CutPrefix(raw, `\\?\`); ok {
		raw = p
	}
	if hasADSSuffix(raw) {
		return "", false
	}
	p := filepath.Clean(raw)
	if hasADSSuffix(p) {
		return "", false
	}
	isDriveRoot := len(p) == 3 && p[1] == ':' && p[2] == '\\' && isASCIIAlpha(p[0])
	if !isDriveRoot {
		p = strings.TrimRight(p, `\`)
	}
	if p == "" {
		return "", false
	}
	return strings.ToLower(p), true
}

func (s *fileActivityStore) isExpired(now, at time.Time) bool {
	return now.Sub(at) >= s.ttl
}

func (s *fileActivityStore) pruneEntry(e *fileActivityEntry, now time.Time) {
	keep := e.sessions[:0]
	for _, rec := range e.sessions {
		if !s.isExpired(now, rec.at) {
			keep = append(keep, rec)
		}
	}
	clear(e.sessions[len(keep):])
	e.sessions = keep
}

func (s *fileActivityStore) sweepExpiredLocked(now time.Time) {
	for elem := s.order.Back(); elem != nil; {
		prev := elem.Prev()
		entry := elem.Value.(*fileActivityEntry)
		s.pruneEntry(entry, now)
		if len(entry.sessions) == 0 {
			s.order.Remove(elem)
			delete(s.entries, entry.key)
		}
		elem = prev
	}
	s.lastSweep = now
}

func (s *fileActivityStore) touchRecordLocked(entry *fileActivityEntry, rec fileActivityRecord) {
	for i := range entry.sessions {
		if entry.sessions[i].session == rec.session {
			entry.sessions[i] = rec
			return
		}
	}
	if len(entry.sessions) >= s.maxSessions {
		oldest := 0
		for i := 1; i < len(entry.sessions); i++ {
			if entry.sessions[i].at.Before(entry.sessions[oldest].at) {
				oldest = i
			}
		}
		entry.sessions[oldest] = rec
		return
	}
	entry.sessions = append(entry.sessions, rec)
}

func (s *fileActivityStore) apply(req *servwire.FileActivityRequest) *servwire.FileActivityAnswer {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	if req == nil {
		return &servwire.FileActivityAnswer{AsOf: now}
	}
	if len(s.entries) > 0 && (s.lastSweep.IsZero() || now.Sub(s.lastSweep) >= fileActivitySweepEvery) {
		s.sweepExpiredLocked(now)
	}

	for _, ev := range req.Record {
		key, ok := canonicalActivityPath(ev.Path)
		if !ok {
			continue
		}
		elem, exists := s.entries[key]
		var entry *fileActivityEntry
		if exists {
			entry = elem.Value.(*fileActivityEntry)
			s.pruneEntry(entry, now)
			s.order.MoveToFront(elem)
		} else {
			if s.order.Len() >= s.maxPaths {
				s.sweepExpiredLocked(now)
				if s.order.Len() >= s.maxPaths {
					if back := s.order.Back(); back != nil {
						evicted := back.Value.(*fileActivityEntry)
						s.order.Remove(back)
						delete(s.entries, evicted.key)
					}
				}
			}
			entry = &fileActivityEntry{key: key}
			elem = s.order.PushFront(entry)
			s.entries[key] = elem
		}
		s.touchRecordLocked(entry, fileActivityRecord{
			session: req.Session,
			program: req.Program,
			action:  ev.Action,
			version: ev.Version,
			at:      now,
		})
	}

	var files []servwire.FileActivitySnapshot
	for _, rawPath := range req.Query {
		key, ok := canonicalActivityPath(rawPath)
		if !ok {
			continue
		}
		elem, exists := s.entries[key]
		if !exists {
			continue
		}
		entry := elem.Value.(*fileActivityEntry)
		s.pruneEntry(entry, now)
		if len(entry.sessions) == 0 {
			s.order.Remove(elem)
			delete(s.entries, key)
			continue
		}
		s.order.MoveToFront(elem)
		var others []servwire.FileActivityPeer
		for _, rec := range entry.sessions {
			if rec.session == req.Session {
				continue
			}
			ago := int64(now.Sub(rec.at) / time.Second)
			if ago < 0 {
				ago = 0
			}
			others = append(others, servwire.FileActivityPeer{
				Session:    rec.session,
				Program:    rec.program,
				Action:     rec.action,
				Version:    rec.version,
				At:         rec.at,
				AgoSeconds: ago,
			})
		}
		if len(others) == 0 {
			continue
		}
		slices.SortFunc(others, func(a, b servwire.FileActivityPeer) int {
			if c := b.At.Compare(a.At); c != 0 {
				return c
			}
			return strings.Compare(a.Session, b.Session)
		})
		files = append(files, servwire.FileActivitySnapshot{
			Path:   rawPath,
			Others: others,
		})
	}

	return &servwire.FileActivityAnswer{AsOf: now, Files: files}
}
