package main

// The APP-ACTIVATION catalog vectors that apply to filedo.exe's command pipe.
// testdata/app-activation/names.json holds the catalog's names vector; set
// APP_ACTIVATION_CATALOG_VECTORS to the catalog's app-activation/vectors folder
// to hold the copy equal to it.

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func appActivationVector(t *testing.T, name string, into interface{}) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "app-activation", name))
	if err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("APP_ACTIVATION_CATALOG_VECTORS"); dir != "" {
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

func TestAppActivationVectors_NamesAndDeliveryBound(t *testing.T) {
	var v struct {
		Shapes []struct {
			Kind     string            `json:"kind"`
			Template string            `json:"template"`
			Values   map[string]any    `json:"values"`
			Name     string            `json:"name"`
		} `json:"shapes"`
		Frozen []struct {
			Product string  `json:"product"`
			Mutex   *string `json:"mutex"`
			Pipe    *string `json:"pipe"`
		} `json:"frozen"`
	}
	appActivationVector(t, "names.json", &v)

	var found bool
	var wantTemplate string
	for _, f := range v.Frozen {
		if f.Product != "filedo" {
			continue
		}
		found = true
		if f.Mutex != nil {
			t.Errorf("filedo frozen mutex = %q, want null (Go CLI holds no mutex)", *f.Mutex)
		}
		if f.Pipe == nil {
			t.Fatal("filedo frozen pipe is null")
		}
		wantTemplate = *f.Pipe
	}
	if !found {
		t.Fatal("names.json has no frozen entry for product \"filedo\"")
	}

	sid := "unknown"
	if tok := windows.GetCurrentProcessToken(); tok != 0 {
		if u, err := tok.GetTokenUser(); err == nil && u.User.Sid != nil {
			sid = u.User.Sid.String()
		}
	}
	var session uint32
	_ = windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session)

	wantPipe := strings.NewReplacer(
		"{userSid}", sid,
		"{session}", itoaU32(session),
	).Replace(wantTemplate)

	if got := appCmdPipeName(); got != wantPipe {
		t.Errorf("appCmdPipeName() = %q, want %q (from template %q)", got, wantPipe, wantTemplate)
	}

	const shapeTemplate = "{app}_{purpose}_{userSid}_{session}"
	var shapePresent bool
	for _, s := range v.Shapes {
		if s.Kind == "pipe" && s.Template == shapeTemplate {
			shapePresent = true
		}
	}
	if !shapePresent {
		t.Errorf("names.json missing pipe shape %q", shapeTemplate)
	}
	wantShape := strings.NewReplacer(
		"{app}", "FileDO",
		"{purpose}", "Commands",
		"{userSid}", sid,
		"{session}", itoaU32(session),
	).Replace(shapeTemplate)
	if got := appCmdPipeName(); got != wantShape {
		t.Errorf("appCmdPipeName() = %q, want %q (shape %q)", got, wantShape, shapeTemplate)
	}

	// APP-ACTIVATION rule 3: connect timeout is bounded in [500 ms, 1000 ms].
	if appCmdDeliveryBound < 500*time.Millisecond || appCmdDeliveryBound > 1000*time.Millisecond {
		t.Errorf("appCmdDeliveryBound = %v, want within [500ms, 1000ms]", appCmdDeliveryBound)
	}
}
