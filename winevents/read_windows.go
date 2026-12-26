package winevents

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	maxText    = 2000 // characters of one message
	timeBudget = 30 * time.Second

	evtQueryChannelPath      = 0x1
	evtQueryReverseDirection = 0x200
	evtRenderEventXML        = 1
	evtFormatMessageEvent    = 1
)

// ErrChannelNotFound is a log that Windows does not have.
const ErrChannelNotFound syscall.Errno = 15007

var (
	modWevtapi                   = windows.NewLazySystemDLL("wevtapi.dll")
	procEvtQuery                 = modWevtapi.NewProc("EvtQuery")
	procEvtNext                  = modWevtapi.NewProc("EvtNext")
	procEvtRender                = modWevtapi.NewProc("EvtRender")
	procEvtClose                 = modWevtapi.NewProc("EvtClose")
	procEvtOpenPublisherMetadata = modWevtapi.NewProc("EvtOpenPublisherMetadata")
	procEvtFormatMessage         = modWevtapi.NewProc("EvtFormatMessage")
	procEvtOpenChannelEnum       = modWevtapi.NewProc("EvtOpenChannelEnum")
	procEvtNextChannelPath       = modWevtapi.NewProc("EvtNextChannelPath")
)

type evtXML struct {
	System struct {
		Provider struct {
			Name string `xml:"Name,attr"`
		} `xml:"Provider"`
		EventID     uint32 `xml:"EventID"`
		Level       int    `xml:"Level"`
		TimeCreated struct {
			SystemTime string `xml:"SystemTime,attr"`
		} `xml:"TimeCreated"`
		EventRecordID uint64 `xml:"EventRecordID"`
		Execution     struct {
			ProcessID uint32 `xml:"ProcessID,attr"`
		} `xml:"Execution"`
		Channel string `xml:"Channel"`
	} `xml:"System"`
	EventData struct {
		Data []string `xml:"Data"`
	} `xml:"EventData"`
}

// Reader reads the logs of one question within one time budget.
type Reader struct {
	clean      func(string) string
	deadline   time.Time
	publishers map[string]uintptr
}

// NewReader makes a reader; clean, which may be nil, rewrites the text of every
// entry. Close it after the last Read.
func NewReader(clean func(string) string) *Reader {
	return &Reader{clean: clean, deadline: time.Now().Add(timeBudget), publishers: map[string]uintptr{}}
}

// Close frees what the reader opened.
func (r *Reader) Close() {
	for _, h := range r.publishers {
		evtClose(h)
	}
}

// Read returns up to limit of the newest entries of one log that match the
// filter of Filter.Query, and reports whether there were more.
func (r *Reader) Read(ctx context.Context, log, filter string, limit int) (items []Event, more bool, err error) {
	more, err = r.read(ctx, log, filter, limit, &items)
	return items, more, err
}

// ChannelName returns the log as Windows itself spells it. A name that is no
// channel of this computer, a file name among them, is ErrChannelNotFound.
func ChannelName(name string) (string, error) {
	if err := procEvtOpenChannelEnum.Find(); err != nil {
		return "", err
	}
	list, _, callErr := procEvtOpenChannelEnum.Call(0, 0)
	if list == 0 {
		return "", callErr
	}
	defer evtClose(list)
	buf := make([]uint16, 1024)
	for {
		var used uint32
		ok, _, callErr := procEvtNextChannelPath.Call(list, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&used)))
		if ok == 0 {
			switch {
			case errors.Is(callErr, windows.ERROR_NO_MORE_ITEMS):
				return "", ErrChannelNotFound
			case errors.Is(callErr, windows.ERROR_INSUFFICIENT_BUFFER) && int(used) > len(buf):
				buf = make([]uint16, used)
				continue
			}
			return "", callErr
		}
		if found := windows.UTF16ToString(buf); strings.EqualFold(found, name) {
			return found, nil
		}
	}
}

// readEventLog adds up to the limit of one log's newest matches to items and
// reports whether there were more.
func (r *Reader) read(ctx context.Context, log, filter string, limit int, items *[]Event) (more bool, err error) {
	logPtr, err := windows.UTF16PtrFromString(log)
	if err != nil {
		return false, fmt.Errorf("%q is not a log name", log)
	}
	filterPtr, err := windows.UTF16PtrFromString(filter)
	if err != nil {
		return false, errors.New("the filter holds a character Windows does not take")
	}
	if err := procEvtQuery.Find(); err != nil {
		return false, err
	}
	results, _, callErr := procEvtQuery.Call(0, uintptr(unsafe.Pointer(logPtr)), uintptr(unsafe.Pointer(filterPtr)),
		evtQueryChannelPath|evtQueryReverseDirection)
	if results == 0 {
		return false, callErr
	}
	defer evtClose(results)
	for n := 0; ; {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if time.Now().After(r.deadline) {
			return false, fmt.Errorf("no answer within %s; narrow --last", timeBudget)
		}
		var batch [16]uintptr
		var got uint32
		ok, _, callErr := procEvtNext.Call(results, uintptr(len(batch)), uintptr(unsafe.Pointer(&batch[0])), 1000, 0, uintptr(unsafe.Pointer(&got)))
		if ok == 0 {
			switch {
			case errors.Is(callErr, windows.ERROR_NO_MORE_ITEMS):
				return false, nil
			case errors.Is(callErr, windows.ERROR_TIMEOUT):
				continue
			}
			return false, callErr
		}
		for i, h := range batch[:got] {
			if n == limit {
				for _, rest := range batch[i:got] {
					evtClose(rest)
				}
				return true, nil
			}
			e, err := r.render(h)
			evtClose(h)
			if err != nil {
				for _, rest := range batch[i+1 : got] {
					evtClose(rest)
				}
				return false, err
			}
			*items = append(*items, e)
			n++
		}
	}
}

func evtClose(h uintptr) {
	if h != 0 {
		procEvtClose.Call(h)
	}
}

func (r *Reader) render(h uintptr) (Event, error) {
	buf := make([]uint16, 4096)
	for {
		var used, props uint32
		ok, _, callErr := procEvtRender.Call(0, h, evtRenderEventXML, uintptr(2*len(buf)),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&props)))
		if ok != 0 {
			break
		}
		if !errors.Is(callErr, windows.ERROR_INSUFFICIENT_BUFFER) || int(used) <= 2*len(buf) {
			return Event{}, callErr
		}
		buf = make([]uint16, used/2+1)
	}
	var x evtXML
	// Some programs write characters XML does not allow; the facts still count.
	dec := xml.NewDecoder(strings.NewReader(strings.Map(func(r rune) rune {
		if r < ' ' && r != '\t' && r != '\n' && r != '\r' {
			return -1
		}
		return r
	}, windows.UTF16ToString(buf))))
	dec.Strict = false
	if err := dec.Decode(&x); err != nil {
		return Event{}, fmt.Errorf("an entry could not be understood: %w", err)
	}
	s := x.System
	e := Event{Log: s.Channel, RecordID: s.EventRecordID, Source: s.Provider.Name, ID: s.EventID, PID: s.Execution.ProcessID}
	if at, err := time.Parse(time.RFC3339Nano, s.TimeCreated.SystemTime); err == nil {
		e.At, e.Time = at, at.UTC().Format(time.RFC3339)
	}
	e.Level = fmt.Sprintf("level-%d", s.Level)
	for word, levels := range levelNumbers {
		for _, n := range levels {
			if n == s.Level {
				e.Level = word
			}
		}
	}
	pub, known := r.publishers[e.Source]
	if !known {
		if p, err := windows.UTF16PtrFromString(e.Source); err == nil {
			pub, _, _ = procEvtOpenPublisherMetadata.Call(0, uintptr(unsafe.Pointer(p)), 0, 0, 0)
		}
		r.publishers[e.Source] = pub
	}
	if pub != 0 {
		e.Message = formatEvent(pub, h)
	}
	if e.Message == "" { // the program that explains its messages is gone
		e.Message = strings.Join(x.EventData.Data, " | ")
	}
	e.Message = strings.TrimSpace(strings.ReplaceAll(e.Message, "\r\n", "\n"))
	if r.clean != nil { // before the cut, so that no half of a secret stays
		e.Message = r.clean(e.Message)
	}
	if text := []rune(e.Message); len(text) > maxText {
		e.Message, e.Truncated = string(text[:maxText]), true
	}
	return e, nil
}

func formatEvent(pub, h uintptr) string {
	buf := make([]uint16, 2048)
	for range 3 {
		var used uint32
		ok, _, callErr := procEvtFormatMessage.Call(pub, h, 0, 0, 0, evtFormatMessageEvent, uintptr(len(buf)),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&used)))
		if ok != 0 {
			return windows.UTF16ToString(buf)
		}
		if !errors.Is(callErr, windows.ERROR_INSUFFICIENT_BUFFER) || int(used) <= len(buf) {
			return ""
		}
		buf = make([]uint16, used)
	}
	return ""
}
