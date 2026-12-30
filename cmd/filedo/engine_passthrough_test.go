//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// decodedChildFrame is the frame of the decoding way, the reference that
// childFrameBytes must equal as parsed JSON.
func decodedChildFrame(t testing.TB, answer []byte, requestID, cmdName string, exitCode int) []byte {
	t.Helper()
	var frame map[string]interface{}
	dec := json.NewDecoder(bytes.NewReader(answer))
	dec.UseNumber()
	if err := dec.Decode(&frame); err != nil {
		t.Fatalf("fixture %.200s: %v", answer, err)
	}
	completeChildFrame(frame, requestID, cmdName, exitCode)
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(frame); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func parsedFrame(t *testing.T, line []byte) map[string]interface{} {
	t.Helper()
	if bytes.Count(line, []byte("\n")) != 1 || line[len(line)-1] != '\n' {
		t.Fatalf("a frame is one line: %.300q", line)
	}
	var v map[string]interface{}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("frame %.300s: %v", line, err)
	}
	return v
}

func assertSameChildFrame(t *testing.T, answer []byte, cmdName string, exitCode int) {
	t.Helper()
	const requestID = `req "<1>" \ Ж`
	got, ok := childFrameBytes(answer, requestID, cmdName, exitCode)
	if !ok {
		t.Fatalf("not passed through: %.300s", answer)
	}
	want := decodedChildFrame(t, answer, requestID, cmdName, exitCode)
	if g, w := parsedFrame(t, got), parsedFrame(t, want); !reflect.DeepEqual(g, w) {
		t.Fatalf("cmd %q exit %d answer %.300s\n got %.600s\nwant %.600s", cmdName, exitCode, answer, got, want)
	}
}

func TestChildFrameBytes_EqualsDecodedFrame(t *testing.T) {
	fixtures := []string{
		`{}`,
		`{ }`,
		`{"schemaVersion":9,"kind":"other","requestId":"child"}`,
		`{"schemaVersion":1,"command":"delete","status":"done","verdict":"Done","exitCode":0,"undo":{"available":true,"runId":12,"storage":"in-place"}}`,
		`{"kind":"x","data":{"kind":"inner","undo":{"runId":3},"requestId":"deep"},"requestId":"y"}`,
		`{"verdict":"Done","undo":{"available":false,"runId":0}}`,
		`{"undo":{"available":true,"runId":99999999999999999},"undoAvailable":false,"undoRunId":7}`,
		`{"undo":{"runId":"r-1"}}`,
		`{"undo":null,"numbers":{"big":12345678901234567890,"frac":1.5e3}}`,
		`{"undo":[1,2]}`,
		`{"command":null,"status":null,"verdict":null,"exitCode":null}`,
		`{"message":"quote \" slash \\ brace } end \\\"","items":[{"a":"]"},[1,"{"],true,null,-1.25]}`,
		"{ \t\"a\" : 1 ,\t\"b\" : [ ] , \"c\":\"ёж \\u2028 <&>\"  }",
		`{"requestId":"child","data":{"x":1},"kind":"z","more":2,"schemaVersion":1}`,
	}
	for _, f := range fixtures {
		for _, cmdName := range []string{"", "copy"} {
			for _, exitCode := range []int{0, 1, 12} {
				assertSameChildFrame(t, []byte(f), cmdName, exitCode)
			}
		}
	}
}

// Answers the verbs a session sends to a child really give.
func TestChildFrameBytes_RealVerbAnswers(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	source := filepath.Join(work, "a.txt")
	if err := os.WriteFile(source, []byte("needle \"quoted\"\nsecond <line>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, "dir")
	copied := filepath.Join(dir, "a.txt")
	for _, argv := range [][]string{
		{"mkdir", dir},
		{"copy", source, dir},
		{"find-text", work, "--pattern", "needle"},
		{"sizes", work},
		{"delete", copied},
		{"delete", copied, "--yes"},
		{"delete", copied, "--yes"},
		{"mkdir", source},
		{"mkdir", os.TempDir()},
	} {
		_, raw, code := runJSONDispatch(t, append(argv, "--json")...)
		answer := []byte(strings.TrimSpace(raw))
		if i := bytes.LastIndexByte(answer, '\n'); i >= 0 {
			answer = bytes.TrimSpace(answer[i+1:])
		}
		assertSameChildFrame(t, answer, argv[0], code)
	}
}

// What is not surely one JSON object is left to the decoding way, which names
// the defect.
func TestChildFrameBytes_LeavesDoubtToTheDecoder(t *testing.T) {
	for name, answer := range map[string]string{
		"cut off":        `{"a":"b`,
		"cut object":     `{"a":1`,
		"not an object":  `[1]`,
		"trailing":       `{"a":1} x`,
		"two objects":    `{"a":1}{"b":2}`,
		"duplicate key":  `{"a":1,"a":2}`,
		"escaped key":    `{"request\u0049d":"child"}`,
		"invalid UTF-8":  "{\"a\":\"\xff\"}",
		"two lines":      "{\"a\":\n1}",
		"empty":          "",
		"a lone bracket": "{",
	} {
		if line, ok := childFrameBytes([]byte(answer), "r", "copy", 0); ok {
			t.Errorf("%s: passed through as %s", name, line)
		}
	}
}

func largeReadTextAnswer(tb testing.TB) []byte {
	text := strings.Repeat("lorem ipsum dolor sit amet \"quoted\" consectetur \\ adipiscing 0123456789\n", 140000)
	ans := machineAnswer{
		SchemaVersion: SchemaVersion, Command: "read-text", Status: "done", Verdict: string(VerdictDone),
		Data: map[string]interface{}{"text": text, "parts": []map[string]interface{}{{"text": text}}},
	}
	raw, err := json.Marshal(ans)
	if err != nil {
		tb.Fatal(err)
	}
	return raw
}

// BenchmarkChildFrame compares both ways of handing on a 20 MB answer.
func BenchmarkChildFrame(b *testing.B) {
	answer := largeReadTextAnswer(b)
	b.Run("decode", func(b *testing.B) {
		b.SetBytes(int64(len(answer)))
		for i := 0; i < b.N; i++ {
			decodedChildFrame(b, answer, "r1", "read-text", 0)
		}
	})
	b.Run("pass", func(b *testing.B) {
		b.SetBytes(int64(len(answer)))
		for i := 0; i < b.N; i++ {
			if _, ok := childFrameBytes(answer, "r1", "read-text", 0); !ok {
				b.Fatal("not passed through")
			}
		}
	})
}
