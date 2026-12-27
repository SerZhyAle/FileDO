package engineclient

import (
	"slices"
	"strings"
	"testing"
)

func TestParseResponse_FullAppCommands014(t *testing.T) {
	raw := "\xef\xbb\xbf" + `{
		"schemaVersion": 1,
		"command": "copy",
		"status": "done",
		"verdict": "Done",
		"exitCode": 0,
		"reason": "",
		"message": "Copied 3 files from C:\\SecretUser\\src to C:\\SecretUser\\dst",
		"elapsedMs": 125,
		"numbers": {
			"filesCopied": 3,
			"bytesCopied": 4096,
			"note": "C:\\SecretUser\\path"
		},
		"items": [
			{"kind": "skipped", "path": "C:\\a.txt", "reason": "file-in-use", "retries": 2},
			{"kind": "unreadable", "path": "C:\\bad|name", "reason": "CreateFile C:\\bad|name: invalid syntax", "reasonCode": "bad-argument"}
		],
		"moreItems": 1,
		"data": {
			"clashList": "C:\\State\\lists\\copy-clash.lst",
			"failedList": "C:\\State\\lists\\copy-failed.lst"
		},
		"undo": {
			"available": true,
			"storage": "recycle-bin",
			"runId": 42,
			"command": "copy"
		},
		"filesLeft": ["C:\\left.tmp"],
		"reports": ["C:\\rep.txt"],
		"unknownFutureField": {"ignored": true}
	}` + "\n"

	resp, err := ParseResponse([]byte(raw))
	if err != nil {
		t.Fatalf("ParseResponse failed: %v", err)
	}
	if resp.SchemaVersion != 1 || resp.Command != "copy" || resp.Status != "done" || resp.Verdict != VerdictDone {
		t.Fatalf("unexpected header: %+v", resp)
	}
	if resp.ExitCode != 0 || resp.ElapsedMs != 125 || !resp.HasMessage {
		t.Fatalf("unexpected metadata: exit=%d elapsed=%d hasMsg=%v", resp.ExitCode, resp.ElapsedMs, resp.HasMessage)
	}
	if len(resp.Items) != 2 || resp.Items[0].Code != "file-in-use" || resp.Items[0].ReasonCode != "" || resp.Items[0].Retries != 2 || resp.MoreItems != 1 {
		t.Fatalf("unexpected items: %+v more=%d", resp.Items, resp.MoreItems)
	}
	if resp.Items[1].Code != `CreateFile C:\bad|name: invalid syntax` || resp.Items[1].ReasonCode != "bad-argument" {
		t.Fatalf("unexpected item[1]: %+v", resp.Items[1])
	}
	if !resp.UndoAvailable || resp.UndoRunID != "42" || resp.Undo == nil || resp.Undo.Storage != "recycle-bin" || resp.Undo.Command != "copy" {
		t.Fatalf("unexpected undo: avail=%v id=%q obj=%+v", resp.UndoAvailable, resp.UndoRunID, resp.Undo)
	}
	if resp.ClashList != `C:\State\lists\copy-clash.lst` || resp.FailedList != `C:\State\lists\copy-failed.lst` {
		t.Fatalf("unexpected lists: clash=%q failed=%q", resp.ClashList, resp.FailedList)
	}
	if !slices.Equal(resp.FilesLeft, []string{`C:\left.tmp`}) || !slices.Equal(resp.Reports, []string{`C:\rep.txt`}) {
		t.Fatalf("unexpected filesLeft/reports: %v / %v", resp.FilesLeft, resp.Reports)
	}

	counts := resp.SafeCounts()
	if counts["filesCopied"] != 3 || counts["bytesCopied"] != 4096 {
		t.Fatalf("SafeCounts = %v, want filesCopied=3 bytesCopied=4096", counts)
	}
	if _, leaked := counts["note"]; leaked {
		t.Fatalf("SafeCounts must omit non-integer string values: %v", counts)
	}

	diag := DiagnosticRecord{
		Verb:     resp.Command,
		Source:   SourceSharedPath,
		ExitCode: resp.ExitCode,
		Code:     resp.Reason,
		Counts:   counts,
	}
	safe := diag.SafeString()
	if strings.Contains(safe, "SecretUser") || strings.Contains(safe, "Copied 3 files") {
		t.Fatalf("SafeString leaked raw message prose: %q", safe)
	}
	if !strings.Contains(safe, "bytesCopied=4096") || !strings.Contains(safe, "filesCopied=3") {
		t.Fatalf("SafeString missing safe integer counts: %q", safe)
	}
}

func TestParseResponse_UndoAndListShapes(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantAvail bool
		wantRunID string
		wantClash string
		wantFail  string
		wantCList []string
		wantFList []string
	}{
		{
			name:      "top-level flat int undoRunId",
			raw:       `{"schemaVersion":1,"command":"move","status":"done","verdict":"Done","exitCode":0,"undoAvailable":true,"undoRunId":99,"clashList":["a","b"],"failedList":["c"]}`,
			wantAvail: true,
			wantRunID: "99",
			wantCList: []string{"a", "b"},
			wantFList: []string{"c"},
		},
		{
			name:      "data flat string undoRunId",
			raw:       `{"schemaVersion":1,"command":"delete","status":"done","verdict":"Done","exitCode":0,"data":{"undoAvailable":true,"undoRunId":"run-77","clashList":"C:\\c.lst","failedList":"C:\\f.lst"}}`,
			wantAvail: true,
			wantRunID: "run-77",
			wantClash: `C:\c.lst`,
			wantFail:  `C:\f.lst`,
		},
		{
			name:      "data nested undo object",
			raw:       `{"schemaVersion":1,"command":"copy","status":"done","verdict":"Done","exitCode":0,"data":{"undo":{"available":true,"runId":12,"storage":"journal"},"clashList":["x"],"failedList":["y","z"]}}`,
			wantAvail: true,
			wantRunID: "12",
			wantCList: []string{"x"},
			wantFList: []string{"y", "z"},
		},
		{
			name:      "nested undo available false",
			raw:       `{"schemaVersion":1,"command":"wipe","status":"done","verdict":"Done","exitCode":0,"undo":{"available":false,"storage":"none"}}`,
			wantAvail: false,
			wantRunID: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := ParseResponse([]byte(tc.raw))
			if err != nil {
				t.Fatalf("ParseResponse failed: %v", err)
			}
			if resp.Undo == nil {
				t.Fatalf("expected non-nil Undo")
			}
			if resp.UndoAvailable != tc.wantAvail || resp.UndoRunID != tc.wantRunID {
				t.Fatalf("undo = (avail=%v, id=%q), want (%v, %q)", resp.UndoAvailable, resp.UndoRunID, tc.wantAvail, tc.wantRunID)
			}
			if resp.ClashList != tc.wantClash || resp.FailedList != tc.wantFail {
				t.Fatalf("list paths = (%q, %q), want (%q, %q)", resp.ClashList, resp.FailedList, tc.wantClash, tc.wantFail)
			}
			if !slices.Equal(resp.ClashItems, tc.wantCList) || !slices.Equal(resp.FailedItems, tc.wantFList) {
				t.Fatalf("list items = (%v, %v), want (%v, %v)", resp.ClashItems, resp.FailedItems, tc.wantCList, tc.wantFList)
			}
		})
	}
}

func TestParseResponse_RejectsInvalidAndUnsupportedSchema(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"empty", "   "},
		{"invalid json", "{bad"},
		{"trailing garbage", `{"schemaVersion":1,"status":"done"} extra`},
		{"missing schemaVersion", `{"status":"done","verdict":"Done","exitCode":0}`},
		{"null schemaVersion", `{"schemaVersion":null,"status":"done"}`},
		{"float schemaVersion", `{"schemaVersion":1.0,"status":"done"}`},
		{"string schemaVersion", `{"schemaVersion":"1","status":"done"}`},
		{"zero schemaVersion", `{"schemaVersion":0,"status":"done"}`},
		{"higher major schemaVersion", `{"schemaVersion":2,"status":"done"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseResponse([]byte(tc.raw))
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if kind, ok := FallbackKindOf(err); !ok || kind != FallbackInvalidOutput {
				t.Fatalf("got kind=(%q, %v), want InvalidOutput", kind, ok)
			}
		})
	}
}
