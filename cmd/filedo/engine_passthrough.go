//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"
)

// A child's answer is handed on without taking it apart (FILEDO-1980): the
// bytes are checked once as one JSON object, only its top-level keys are read,
// and the frame is the session's own fields followed by the child's members
// unchanged. Anything this reading is not sure of goes to completeChildFrame,
// which decodes the whole answer.

// completeChildFrame is what the session writes over a decoded child answer:
// its own envelope, the defaults for what the child left out and the undo
// fields lifted to the top. childFrameBytes gives the same answer.
func completeChildFrame(frame map[string]interface{}, requestID, cmdName string, exitCode int) {
	frame["schemaVersion"] = engineSchemaVersion
	frame["kind"] = "result"
	frame["requestId"] = requestID
	if _, ok := frame["command"]; !ok && cmdName != "" {
		frame["command"] = cmdName
	}
	if _, ok := frame["exitCode"]; !ok {
		frame["exitCode"] = exitCode
	}
	if _, ok := frame["verdict"]; !ok {
		if exitCode == 0 {
			frame["verdict"] = string(VerdictDone)
		} else {
			frame["verdict"] = string(VerdictNotProven)
		}
	}
	if _, ok := frame["status"]; !ok {
		if exitCode == 0 {
			frame["status"] = "done"
		} else {
			frame["status"] = "not-proven"
		}
	}
	projectUndoMetadata(frame)
}

type jsonMember struct {
	key        string
	start      int // the opening quote of the key
	valueStart int
	end        int // past the value
}

// topJSONMembers reads the top-level members of obj, which json.Valid has
// accepted and which begins with `{`. false: a key is written with an escape or
// appears twice, so only a decoder can say what it means.
func topJSONMembers(obj []byte) ([]jsonMember, bool) {
	var out []jsonMember
	seen := map[string]bool{}
	i := skipJSONSpace(obj, 1)
	for i < len(obj) && obj[i] == '"' {
		keyEnd := skipJSONString(obj, i)
		if keyEnd < 0 {
			return nil, false
		}
		name := obj[i+1 : keyEnd-1]
		if bytes.IndexByte(name, '\\') >= 0 || seen[string(name)] {
			return nil, false
		}
		m := jsonMember{key: string(name), start: i}
		seen[m.key] = true
		j := skipJSONSpace(obj, keyEnd)
		if j >= len(obj) || obj[j] != ':' {
			return nil, false
		}
		m.valueStart = skipJSONSpace(obj, j+1)
		m.end = skipJSONValue(obj, m.valueStart)
		if m.end < 0 {
			return nil, false
		}
		out = append(out, m)
		i = skipJSONSpace(obj, m.end)
		if i < len(obj) && obj[i] == ',' {
			i = skipJSONSpace(obj, i+1)
		}
	}
	return out, i == len(obj)-1 && obj[i] == '}'
}

func skipJSONSpace(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\r' || b[i] == '\n') {
		i++
	}
	return i
}

// skipJSONString returns the index past the string that opens at i, or -1.
func skipJSONString(b []byte, i int) int {
	for j := i + 1; j < len(b); j++ {
		k := bytes.IndexByte(b[j:], '"')
		if k < 0 {
			break
		}
		j += k
		slashes := 0
		for s := j - 1; s > i && b[s] == '\\'; s-- {
			slashes++
		}
		if slashes%2 == 0 {
			return j + 1
		}
	}
	return -1
}

// skipJSONValue returns the index past the value that starts at i, or -1.
func skipJSONValue(b []byte, i int) int {
	if i >= len(b) {
		return -1
	}
	switch b[i] {
	case '"':
		return skipJSONString(b, i)
	case '{', '[':
		depth := 0
		for j := i; j < len(b); j++ {
			switch b[j] {
			case '"':
				end := skipJSONString(b, j)
				if end < 0 {
					return -1
				}
				j = end - 1
			case '{', '[':
				depth++
			case '}', ']':
				if depth--; depth == 0 {
					return j + 1
				}
			}
		}
		return -1
	}
	for j := i; j < len(b); j++ {
		switch b[j] {
		case ',', '}', ']', ' ', '\t', '\r', '\n':
			return j
		}
	}
	return -1
}

// childFrameBytes builds the result frame line from a child's answer. false:
// the answer is not one sound JSON object this reading is sure of.
func childFrameBytes(answer []byte, requestID, cmdName string, exitCode int) ([]byte, bool) {
	if len(answer) < 2 || answer[0] != '{' || bytes.IndexByte(answer, '\n') >= 0 ||
		!utf8.Valid(answer) || !json.Valid(answer) {
		return nil, false
	}
	members, ok := topJSONMembers(answer)
	if !ok {
		return nil, false
	}
	has := map[string]bool{}
	var undo []byte
	for _, m := range members {
		has[m.key] = true
		if m.key == "undo" {
			undo = answer[m.valueStart:m.end]
		}
	}

	var head bytes.Buffer
	enc := json.NewEncoder(&head)
	enc.SetEscapeHTML(false)
	sep := byte('{')
	add := func(key string, value interface{}) bool {
		head.WriteByte(sep)
		sep = ','
		head.WriteByte('"')
		head.WriteString(key)
		head.WriteString(`":`)
		if err := enc.Encode(value); err != nil {
			return false
		}
		head.Truncate(head.Len() - 1) // the encoder's line end
		return true
	}

	// The session's own fields and the defaults, decided by completeChildFrame
	// on the members it looks at: an absent one is what it adds.
	own := map[string]interface{}{}
	for _, key := range []string{"command", "exitCode", "verdict", "status", "undoAvailable", "undoRunId"} {
		if has[key] {
			own[key] = nil
		}
	}
	if undo != nil {
		var value interface{}
		dec := json.NewDecoder(bytes.NewReader(undo))
		dec.UseNumber()
		if dec.Decode(&value) != nil {
			return nil, false
		}
		own["undo"] = value
	}
	completeChildFrame(own, requestID, cmdName, exitCode)
	for _, key := range []string{"schemaVersion", "kind", "requestId", "command", "exitCode", "verdict", "status", "undoAvailable", "undoRunId"} {
		value, set := own[key]
		replaced := key == "schemaVersion" || key == "kind" || key == "requestId"
		if set && (replaced || !has[key]) && !add(key, value) {
			return nil, false
		}
	}

	frame := make([]byte, 0, head.Len()+len(answer)+2)
	frame = append(frame, head.Bytes()...)
	// The child's members, copied in runs; its own envelope is left out.
	runStart, runEnd := -1, 0
	flush := func() {
		if runStart >= 0 {
			frame = append(frame, ',')
			frame = append(frame, answer[runStart:runEnd]...)
			runStart = -1
		}
	}
	for _, m := range members {
		if m.key == "schemaVersion" || m.key == "kind" || m.key == "requestId" {
			flush()
			continue
		}
		if runStart < 0 {
			runStart = m.start
		}
		runEnd = m.end
	}
	flush()
	return append(frame, '}', '\n'), true
}

// passChildAnswer writes the child's answer as the call's result without
// decoding it; false: the caller takes the answer apart as before.
func (s *engineServer) passChildAnswer(c *engineActiveCall, answer []byte, cmdName string, exitCode int) bool {
	line, ok := childFrameBytes(answer, c.req.RequestID, cmdName, exitCode)
	if !ok {
		return false
	}
	s.writeResultLine(c, line)
	return true
}
