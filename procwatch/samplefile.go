package procwatch

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// sampleFile receives one row per sample, each handed to Windows at once so a
// killed watch keeps what it had read.
type sampleFile struct {
	f   *os.File
	csv *csv.Writer // nil for JSON lines
}

// sampleFormat names the format an extension asks for.
func sampleFormat(path string) (string, error) {
	switch ext := strings.ToLower(filepath.Ext(path)); ext {
	case ".csv", ".jsonl":
		return ext, nil
	}
	return "", errors.New("the sample file must end in .csv or .jsonl")
}

// createSampleFile makes a new file and refuses an existing one.
func createSampleFile(path string) (*sampleFile, error) {
	format, err := sampleFormat(path)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, fmt.Errorf("create the sample file: %w", err)
	}
	s := &sampleFile{f: f}
	if format == ".csv" {
		s.csv = csv.NewWriter(f)
		if err := s.row([]string{"time", "members", "workingSetBytes", "privateBytes", "handles", "threads", "gdiObjects", "userObjects"}); err != nil {
			f.Close()
			return nil, fmt.Errorf("write %s: %w", path, err)
		}
	}
	return s, nil
}

// Write appends one sample; a metric not read is an empty cell or a left-out field.
func (s *sampleFile) Write(v Sample) error {
	v.Time = v.Time.UTC()
	if s.csv == nil {
		line, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, err = s.f.Write(append(line, '\n'))
		return err
	}
	row := []string{v.Time.Format(time.RFC3339Nano), strconv.Itoa(v.Members)}
	for _, n := range []*uint64{v.WorkingSetBytes, v.PrivateBytes, v.Handles, v.Threads, v.GDIObjects, v.UserObjects} {
		cell := ""
		if n != nil {
			cell = strconv.FormatUint(*n, 10)
		}
		row = append(row, cell)
	}
	return s.row(row)
}

func (s *sampleFile) row(row []string) error {
	if err := s.csv.Write(row); err != nil {
		return err
	}
	s.csv.Flush()
	return s.csv.Error()
}

func (s *sampleFile) Close() error { return s.f.Close() }
