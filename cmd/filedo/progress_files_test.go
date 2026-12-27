package main

import (
	"fmt"
	"path/filepath"
	"testing"
)

// FILEDO-1639: the parallel copy engine names the files in its `progress`
// events (CLI-EVENT-STREAM rule 20).

// fileEndings collects the ending entries of every `progress` event by name and
// adds up filesOmitted.
func fileEndings(t *testing.T, events []jobEvent) (map[string][]map[string]interface{}, int) {
	t.Helper()
	endings := map[string][]map[string]interface{}{}
	omitted := 0
	for _, ev := range events {
		if ev.Kind != "progress" {
			continue
		}
		if n, ok := num(ev, "filesOmitted"); ok {
			omitted += int(n)
		}
		list, _ := ev.Data["files"].([]interface{})
		for _, item := range list {
			f, ok := item.(map[string]interface{})
			if !ok {
				t.Fatalf("bad files entry: %v", item)
			}
			name, _ := f["name"].(string)
			if f["state"] != "copying" {
				endings[name] = append(endings[name], f)
			}
		}
	}
	return endings, omitted
}

func TestProgressFilesEveryCopiedFileOnce(t *testing.T) {
	isolateState(t)
	src := filepath.Join(t.TempDir(), "src")
	sizes := map[string]int{}
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("f%02d.bin", i)
		if i%2 == 1 {
			name = filepath.Join("sub", name)
		}
		sizes[name] = 1000 + i
		writeFile(t, filepath.Join(src, name), patternBytes(sizes[name], byte(i)))
	}
	read := withJobEvents(t)
	if _, err := runCopyEngine("fastcopy", src, filepath.Join(t.TempDir(), "dst"), NewFastCopyConfig(), nil, newInterruptHandlerNoSignals()); err != nil {
		t.Fatal(err)
	}
	endings, omitted := fileEndings(t, read())
	if omitted != 0 || len(endings) != len(sizes) {
		t.Fatalf("listed %d files, omitted %d, want %d and 0", len(endings), omitted, len(sizes))
	}
	for name, size := range sizes {
		e := endings[name]
		if len(e) != 1 || e[0]["state"] != "done" || e[0]["doneBytes"] != float64(size) || e[0]["totalBytes"] != float64(size) {
			t.Errorf("%s: %v, want one done entry of %d bytes", name, e, size)
		}
	}
}

func TestProgressFilesFailedFile(t *testing.T) {
	isolateState(t)
	src := filepath.Join(t.TempDir(), "src")
	writeFile(t, filepath.Join(src, "good.bin"), patternBytes(100, 1))
	writeFile(t, filepath.Join(src, "bad.bin"), patternBytes(100, 2))
	defer lockFile(t, filepath.Join(src, "bad.bin"))()
	read := withJobEvents(t)
	if _, err := runCopyEngine("fastcopy", src, filepath.Join(t.TempDir(), "dst"), NewFastCopyConfig(), nil, newInterruptHandlerNoSignals()); err == nil {
		t.Fatal("a copy with an unreadable file reported success")
	}
	endings, _ := fileEndings(t, read())
	if e := endings["bad.bin"]; len(e) != 1 || e[0]["state"] != "failed" {
		t.Errorf("bad.bin: %v, want one failed entry", e)
	}
	if e := endings["good.bin"]; len(e) != 1 || e[0]["state"] != "done" {
		t.Errorf("good.bin: %v, want one done entry", e)
	}
}

func TestProgressFilesBounded(t *testing.T) {
	var files progressFiles
	for i := 0; i < maxProgressFiles+7; i++ {
		files.start(fmt.Sprint(i), 1).end("done", 1)
	}
	list, omitted := files.take()
	if len(list) != maxProgressFiles || omitted != 7 {
		t.Fatalf("listed %d, omitted %d", len(list), omitted)
	}
	if list, omitted = files.take(); len(list) != 0 || omitted != 0 {
		t.Fatalf("an ending was listed again: %v, %d", list, omitted)
	}
}
