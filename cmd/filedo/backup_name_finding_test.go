package main

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

// FILEDO-1404: every entry left out for its name is named on its own warning
// finding with name-unsupported and details.file, the trailing dot or space kept
// (CLI-EVENT-STREAM 0.27 item AB). A folder holding entries is not counted.
func TestBackupNameUnsupportedFindings(t *testing.T) {
	e := newGenEnv(t)
	events := stopRunFixture(t)
	x := `\\?\` + e.src + `\`
	made := []string{`dir.`, `empty `, `dot.`, `space `, `dir.\in`}
	t.Cleanup(func() {
		for i := len(made) - 1; i >= 0; i-- {
			os.Remove(x + made[i])
		}
	})
	for _, d := range made[:2] {
		if err := os.Mkdir(x+d, 0o755); err != nil {
			t.Skipf("this volume does not take such names: %v", err)
		}
	}
	for _, f := range made[2:] {
		if err := os.WriteFile(x+f, []byte("x"), 0o644); err != nil {
			t.Skipf("this volume does not take such names: %v", err)
		}
	}

	got, err := e.run(t, 1)
	if reasonOf(err) != reasonBackupIncomplete || failureExitCode(err) != 2 {
		t.Fatalf("err %v (reason %q), want backup-incomplete exit 2", err, reasonOf(err))
	}
	if v := got["leftOutFiles"]; v != 4 {
		t.Errorf("leftOutFiles = %v, want 4", v)
	}

	var named []string
	for _, ev := range readEvents(t, events) {
		if ev["kind"] != "finding" {
			continue
		}
		d := ev["data"].(map[string]interface{})
		det, _ := d["details"].(map[string]interface{})
		if d["type"] != "warning" || det["reason"] != reasonNameUnsupported {
			t.Errorf("unexpected finding %v", d)
			continue
		}
		file, _ := det["file"].(string)
		named = append(named, file)
	}
	sort.Strings(named)
	// Not filepath.Join: the expected text keeps every ending as written.
	sep := string(filepath.Separator)
	want := []string{e.src + sep + `dir.` + sep + `in`, e.src + sep + `dot.`, e.src + sep + `empty `, e.src + sep + `space `}
	sort.Strings(want)
	if !reflect.DeepEqual(named, want) {
		t.Errorf("details.file = %q, want %q", named, want)
	}
}
