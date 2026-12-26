package histstore

import (
	"encoding/json"
	"math"
	"unicode/utf8"
)

// lineReader reads the lines of one segment. A day holds millions of lines of
// processes and folders, all of the same few forms; package json takes 2 us for
// each. What the reader does not know goes to package json as a whole line.
type lineReader struct {
	names map[string]string // the texts that come again and again, one copy of each
	buf   []byte
}

func (r *lineReader) line(data []byte) (Line, bool) {
	if l, ok := r.known(data); ok {
		return l, true
	}
	var l Line
	return l, json.Unmarshal(data, &l) == nil
}

// known reads an object of plain numbers, texts and true or false under the names
// this package writes, without spaces. It reports false for anything else.
func (r *lineReader) known(b []byte) (l Line, ok bool) {
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	if len(b) < 2 || b[0] != '{' || b[len(b)-1] != '}' {
		return l, false
	}
	b = b[1:]
	for {
		// "key":
		if len(b) == 0 || b[0] != '"' {
			return l, false
		}
		end := 1
		for end < len(b) && b[end] != '"' {
			end++
		}
		if end+2 >= len(b) || b[end+1] != ':' {
			return l, false
		}
		key := b[1:end]
		b = b[end+2:]

		var n int64
		used := 0
		switch string(key) {
		case "k", "pname", "name", "state", "path", "reason", "vol":
			var text []byte
			if text, used = r.text(b); used == 0 {
				return l, false
			}
			s := r.once(text)
			switch string(key) {
			case "k":
				l.K = s
			case "pname":
				l.PName = s
			case "name":
				l.Name = s
			case "state":
				l.State = s
			case "path":
				l.Path = s
			case "reason":
				l.Reason = s
			case "vol":
				l.Vol = s
			}
		case "cmd":
			var text []byte
			if text, used = r.text(b); used == 0 {
				return l, false
			}
			l.Cmd = string(text)
		case "cut":
			switch {
			case len(b) >= 4 && string(b[:4]) == "true":
				l.Cut, used = true, 4
			case len(b) >= 5 && string(b[:5]) == "false":
				l.Cut, used = false, 5
			default:
				return l, false
			}
		default:
			if n, used = number(b); used == 0 {
				return l, false
			}
			small := n >= 0 && n <= math.MaxUint32
			switch string(key) {
			case "t":
				l.T = n
			case "start":
				l.Start = n
			case "pstart":
				l.PStart = n
			case "from":
				l.From = n
			case "to":
				l.To = n
			case "created":
				l.Created = n
			case "deleted":
				l.Deleted = n
			case "changed":
				l.Changed = n
			case "movedIn":
				l.MovedIn = n
			case "movedOut":
				l.MovedOut = n
			case "bytes":
				l.Bytes = n
			case "pid":
				if l.PID = uint32(n); !small {
					return l, false
				}
			case "ppid":
				if l.PPID = uint32(n); !small {
					return l, false
				}
			case "code":
				if l.Code = uint32(n); !small {
					return l, false
				}
			default:
				return l, false
			}
		}
		b = b[used:]
		if len(b) == 1 && b[0] == '}' {
			return l, true
		}
		if len(b) == 0 || b[0] != ',' {
			return l, false
		}
		b = b[1:]
	}
}

// once returns the text of b without making a new one each time.
func (r *lineReader) once(b []byte) string {
	if s, ok := r.names[string(b)]; ok {
		return s
	}
	s := string(b)
	if r.names == nil {
		r.names = map[string]string{}
	}
	r.names[s] = s
	return s
}

// number reads a whole number that is followed by something; used is 0 for any other.
func number(b []byte) (n int64, used int) {
	i := 0
	if len(b) > 0 && b[0] == '-' {
		i = 1
	}
	first := i
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		n = n*10 + int64(b[i]-'0')
		i++
	}
	// 18 digits always fit; json allows no zero in front, and -0 is not a whole number to it.
	if i == first || i-first > 18 || i == len(b) || b[first] == '0' && i > 1 {
		return 0, 0
	}
	if first == 1 {
		n = -n
	}
	return n, i
}

// text reads a text in quotes; used is 0 when package json has to do it. The
// bytes are valid until the next call.
func (r *lineReader) text(b []byte) (text []byte, used int) {
	if len(b) == 0 || b[0] != '"' {
		return nil, 0
	}
	plain, wide := true, false
	i := 1
	for ; i < len(b) && b[i] != '"'; i++ {
		switch c := b[i]; {
		case c == '\\':
			plain = false
			i++ // the next one is not the end
		case c < 0x20:
			return nil, 0
		case c >= utf8.RuneSelf:
			wide = true
		}
	}
	if i >= len(b) || wide && !utf8.Valid(b[1:i]) {
		return nil, 0
	}
	if plain {
		return b[1:i], i + 1
	}
	out := r.buf[:0]
	for j := 1; j < i; j++ {
		c := b[j]
		if c == '\\' {
			j++
			switch b[j] {
			case '"', '\\', '/':
				c = b[j]
			case 'n':
				c = '\n'
			case 'r':
				c = '\r'
			case 't':
				c = '\t'
			case 'b':
				c = '\b'
			case 'f':
				c = '\f'
			default:
				return nil, 0 // \u and what is no escape at all
			}
		}
		out = append(out, c)
	}
	r.buf = out
	return out, i + 1
}
