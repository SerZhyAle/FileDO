package main

// The APP-COMMANDS conformance vectors, as far as they apply to filedo.exe.
// testdata/app-commands holds the catalog's vectors; set
// APP_COMMANDS_CATALOG_VECTORS to the catalog's app-commands/vectors folder to
// hold the copies equal to it.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Microsoft/go-winio"
)

func appCmdVector(t *testing.T, name string, into interface{}) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "app-commands", name))
	if err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("APP_COMMANDS_CATALOG_VECTORS"); dir != "" {
		cat, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		lf := func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }
		if !bytes.Equal(lf(cat), lf(body)) {
			t.Fatalf("the catalog's %s differs from the copy in testdata", name)
		}
	}
	if err := json.Unmarshal(body, into); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

// Cases that rest on a feature the parser of filedo.exe does not have: its
// manifest has no verb that needs it, and its aliases are the frozen starts
// main() reads itself. repeated-option is the one difference kept on purpose:
// a repeated option has always been refused here with exit 10.
var appCmdVectorsNotApplied = map[string]string{
	"repeated-option":                      "shipped refusal",
	"double-dash-ends-options":             "no verb takes a bare value",
	"default-verb-for-a-path":              "open is served by filedo_win.exe",
	"reserved-word-reached-by-a-separator": "open is served by filedo_win.exe",
	"alias-case":                           "no alias of this kind",
	"alias-placeholder":                    "no alias of this kind",
	"alias-implies-option":                 "no alias of this kind",
	"empty-command-line":                   "frozen start, not parsed",
}

func TestAppCmdVectors_CommandLine(t *testing.T) {
	var v struct {
		Manifest json.RawMessage `json:"manifest"`
		Cases    []struct {
			Name    string                   `json:"name"`
			Argv    []string                 `json:"argv"`
			Outcome string                   `json:"outcome"`
			Command string                   `json:"command"`
			Options map[string][]interface{} `json:"options"`
			Reason  string                   `json:"reason"`
		} `json:"cases"`
	}
	appCmdVector(t, "command-line.json", &v)

	var m appCmdManifest
	if err := json.Unmarshal(bytes.ReplaceAll(v.Manifest, []byte("exampleapp.exe"), []byte("filedo.exe")), &m); err != nil {
		t.Fatal(err)
	}
	savedHeader, savedWords := appCmdHeaderCache, appCmdFirstWords
	defer func() { appCmdHeaderCache, appCmdFirstWords = savedHeader, savedWords }()
	appCmdHeaderCache, appCmdFirstWords = &m, map[string]bool{}
	for _, c := range m.Commands {
		appCmdFirstWords[strings.Fields(c.Name)[0]] = true
	}

	for _, c := range v.Cases {
		if appCmdVectorsNotApplied[c.Name] != "" {
			continue
		}
		e, rest := appCommandOf(c.Argv)
		if c.Reason == reasonUnknownVerb {
			if e != nil {
				t.Errorf("%s: read as %q, want no verb", c.Name, e.Name)
			}
			continue
		}
		if e == nil {
			t.Errorf("%s: no verb found", c.Name)
			continue
		}
		got, problem := parseAppCmdArgs(e, rest)
		if c.Outcome == "refused" {
			if problem == "" {
				t.Errorf("%s: accepted, want %s", c.Name, c.Reason)
			}
			continue
		}
		want := appCmdOptions{}
		for name, values := range c.Options {
			switch x := values[0].(type) {
			case bool:
				want[name] = strconv.FormatBool(x)
			case string:
				want[name] = x
			}
		}
		if problem != "" || e.Name != c.Command || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %q %v %q, want %q %v", c.Name, e.Name, got, problem, c.Command, want)
		}
	}
}

func TestAppCmdVectors_Vocabulary(t *testing.T) {
	var v struct {
		Reasons []struct {
			Reason   string  `json:"reason"`
			Status   *string `json:"status"`
			ExitCode int     `json:"exitCode"`
		} `json:"reasons"`
		Verdicts []struct {
			Status   string `json:"status"`
			ExitCode int    `json:"exitCode"`
			Verdict  string `json:"verdict"`
		} `json:"verdicts"`
	}
	appCmdVector(t, "vocabulary.json", &v)
	for _, c := range v.Verdicts {
		if got := appCmdVerdict(c.Status, c.ExitCode); got != c.Verdict {
			t.Errorf("verdict of %s %d is %q, want %q", c.Status, c.ExitCode, got, c.Verdict)
		}
	}

	src, err := os.ReadFile("appcmd.go")
	if err != nil {
		t.Fatal(err)
	}
	used := regexp.MustCompile(`refuse\("([a-z]+)", (\d+), "([a-z-]+)"`).FindAllStringSubmatch(string(src), -1)
	if len(used) == 0 {
		t.Fatal("no refusal found in appcmd.go")
	}
	for _, u := range used {
		for _, r := range v.Reasons {
			// A token outside the table (wrong-owner) is FileDO's own (rule 12).
			if r.Reason != u[3] {
				continue
			}
			if u[2] != strconv.Itoa(r.ExitCode) || (r.Status != nil && u[1] != *r.Status) {
				t.Errorf("reason %s is answered as %s %s", u[3], u[1], u[2])
			}
		}
	}
}

// sameJSONMembers reports the members of got that differ from want.
func sameJSONMembers(t *testing.T, name string, got interface{}, want string, exact bool) {
	t.Helper()
	line, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var g, w map[string]interface{}
	if err := json.Unmarshal(line, &g); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	for k, val := range g {
		if !reflect.DeepEqual(val, w[k]) {
			t.Errorf("%s: member %s is %v, want %v", name, k, val, w[k])
		}
	}
	if exact && len(g) != len(w) {
		t.Errorf("%s: %s, want %s", name, line, want)
	}
}

func TestAppCmdVectors_RequestResponse(t *testing.T) {
	var v struct {
		RequestCases []struct {
			Name         string `json:"name"`
			Request      string `json:"request"`
			ResponseLine string `json:"responseLine"`
		} `json:"requestCases"`
		Readings []struct {
			Name          string  `json:"name"`
			SentRequestID string  `json:"sentRequestId"`
			ReceivedLine  *string `json:"receivedLine"`
			ExitCode      int     `json:"exitCode"`
		} `json:"readings"`
	}
	appCmdVector(t, "request-response.json", &v)

	for _, c := range v.RequestCases {
		var resp appCmdResponse
		if err := json.Unmarshal([]byte(c.ResponseLine), &resp); err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		sameJSONMembers(t, c.Name, resp, c.ResponseLine, true)
		var req appCmdRequest
		// The two lines this side never sends.
		if c.Name == "not-json" || c.Name == "no-request-id" {
			continue
		}
		if err := json.Unmarshal([]byte(c.Request), &req); err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		sameJSONMembers(t, c.Name, req, c.Request, false)
	}

	for _, r := range v.Readings {
		t.Run(r.Name, func(t *testing.T) {
			pipe := testPipePath(t)
			newAppCmdHarness(t, pipe)
			l, err := winio.ListenPipe(pipe, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { closeTestPipe(t, l) })
			go func() {
				c, err := l.Accept()
				if err != nil {
					return
				}
				defer c.Close()
				line, err := bufio.NewReader(c).ReadBytes('\n')
				var req appCmdRequest
				if err != nil || json.Unmarshal(line, &req) != nil || r.ReceivedLine == nil {
					return
				}
				_, _ = c.Write([]byte(strings.ReplaceAll(*r.ReceivedLine, r.SentRequestID, req.RequestID) + "\n"))
			}()
			if code := runAppCmd(t, "status", "--json"); code != r.ExitCode {
				t.Errorf("exit %d, want %d", code, r.ExitCode)
			}
		})
	}
}

func TestAppCmdVectors_SizeBounds(t *testing.T) {
	type sized struct {
		Name    string `json:"name"`
		Prefix  string `json:"prefix"`
		Filler  string `json:"filler"`
		Count   int    `json:"count"`
		Suffix  string `json:"suffix"`
		Outcome string `json:"outcome"`
	}
	var v struct {
		Requests  []sized `json:"requests"`
		Arguments []sized `json:"arguments"`
		Responses []sized `json:"responses"`
	}
	appCmdVector(t, "size-bounds.json", &v)
	text := func(s sized) string { return s.Prefix + strings.Repeat(s.Filler, s.Count) + s.Suffix }
	tooLarge := func(args []string) bool {
		h := newAppCmdHarness(t, testPipePath(t))
		code := runAppCmd(t, append([]string{"status", "--json"}, args...)...)
		return code == 10 && strings.Contains(h.out.String(), `"reason":"too-large"`)
	}
	for _, c := range v.Arguments {
		if got := tooLarge([]string{text(c)}); got != (c.Outcome == "refused") {
			t.Errorf("%s: too-large is %v", c.Name, got)
		}
	}
	// The request this side builds carries more members than the vector's
	// under-bound line, so only the refused requests apply.
	for _, c := range v.Requests {
		if c.Outcome != "refused" {
			continue
		}
		var req appCmdRequest
		if err := json.Unmarshal([]byte(text(c)), &req); err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		if !tooLarge(req.Args) {
			t.Errorf("%s: not refused as too-large", c.Name)
		}
	}
	for _, c := range v.Responses {
		if c.Outcome != "sent" {
			continue
		}
		line, err := readAppCmdLine(strings.NewReader(text(c)+"\n"), appCmdMaxRequestBytes)
		if err != nil || len(line) != len(text(c)) {
			t.Errorf("%s: read %d bytes, %v", c.Name, len(line), err)
		}
	}
}
