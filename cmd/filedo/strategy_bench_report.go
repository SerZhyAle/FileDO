package main

// The strategy bench report (FILEDO-0601, FILEDO-0602). The shape is fixed by
// strategy_bench_report.schema.json; a test holds the two together.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"sort"
	"time"

	"golang.org/x/sys/windows"

	"filedo/statedir"
)

const (
	benchReportSchemaVersion = 2

	benchCheckOK       = "ok"
	benchCheckMismatch = "mismatch"
	benchCheckNotRun   = "not-checked"

	benchStatusCompleted = "completed"
	benchStatusFailed    = "failed"
	benchStatusStopped   = "stopped"
)

type benchMachine struct {
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	CPUs          int    `json:"cpus"`
	FileDOVersion string `json:"fileDoVersion"`
}

type benchDrive struct {
	Path       string `json:"path"`
	Kind       string `json:"kind"`
	FileSystem string `json:"fileSystem"`
	TotalBytes uint64 `json:"totalBytes"`
	FreeBytes  uint64 `json:"freeBytes"`
}

type benchClassLayout struct {
	benchClass
	TotalBytes int64  `json:"totalBytes"`
	TreeSHA256 string `json:"treeSha256"`
}

type benchRow struct {
	Verb            string  `json:"verb"`
	Class           string  `json:"class"`
	Strategy        string  `json:"strategy"`
	Repeat          int     `json:"repeat"`
	ExitCode        int     `json:"exitCode"`
	WallMs          float64 `json:"wallMs"`
	ThroughputMiBps float64 `json:"throughputMiBps"`
	FilesPerSecond  float64 `json:"filesPerSecond"`
	CPUMs           float64 `json:"cpuMs"`
	// PlanningMs is null for a verb whose planning is not measured apart.
	PlanningMs *float64 `json:"planningMs"`
	ByteCheck  string   `json:"byteCheck"`
	Detail     string   `json:"detail,omitempty"`
}

type benchReport struct {
	SchemaVersion int          `json:"schemaVersion"`
	StartedAt     string       `json:"startedAt"`
	FinishedAt    string       `json:"finishedAt"`
	Status        string       `json:"status"`
	Error         string       `json:"error,omitempty"`
	Machine       benchMachine `json:"machine"`
	Source        benchDrive   `json:"source"`
	Target        benchDrive   `json:"target"`
	Seed          uint64       `json:"seed"`
	Profile       string       `json:"profile"`
	RepeatCount   int          `json:"repeatCount"`
	// OSCache records how the file cache was treated between runs.
	OSCache    string              `json:"osCache"`
	Classes    []benchClassLayout  `json:"classes"`
	Strategies []benchStrategySpec `json:"strategies"`
	Runs       []benchRow          `json:"runs"`
	Cells      []benchCellSummary  `json:"cells"`
	Winners    []benchClassWinner  `json:"winners"`
	Comparison *benchComparison    `json:"comparison,omitempty"`
	Warnings   []string            `json:"warnings"`
}

// digest is one hash over the whole tree: paths, sizes and contents.
func (m benchManifest) digest() string {
	paths := make([]string, 0, len(m))
	for p := range m {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	sum := sha256.New()
	for _, p := range paths {
		fmt.Fprintf(sum, "%s\x00%d\x00%s\n", p, m[p].Size, m[p].SHA256)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

func benchDriveFacts(path string) benchDrive {
	d := benchDrive{Path: path, Kind: detectOpDriveKind(path).String()}
	if info, err := AnalyzeDrive(extractDriveLetter(path)); err == nil {
		d.FileSystem, d.TotalBytes, d.FreeBytes = info.FileSystem, info.TotalSize, info.FreeSize
	}
	return d
}

func newBenchReport(o benchOptions, s *benchSpace) *benchReport {
	v := windows.RtlGetVersion()
	osCache := benchCacheBypassLabel
	if !o.usesCacheBypass() {
		osCache = benchCacheNoneLabel
	}
	strats := o.effectiveStrategies()
	return &benchReport{
		SchemaVersion: benchReportSchemaVersion,
		StartedAt:     time.Now().UTC().Format(time.RFC3339),
		Machine: benchMachine{
			OS:            fmt.Sprintf("windows %d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber),
			Arch:          runtime.GOARCH,
			CPUs:          runtime.NumCPU(),
			FileDOVersion: version,
		},
		Source:      benchDriveFacts(s.source),
		Target:      benchDriveFacts(s.target),
		Seed:        o.seed,
		Profile:     o.profile,
		RepeatCount: o.repeat,
		OSCache:     osCache,
		Classes:     []benchClassLayout{},
		Strategies:  strats,
		Runs:        []benchRow{},
		Cells:       []benchCellSummary{},
		Winners:     []benchClassWinner{},
		Warnings:    []string{},
	}
}

// finish sets the status, aggregates cells and winners, runs optional baseline
// comparison, and returns the exit code.
func (r *benchReport) finish(ctx context.Context, failure error) int {
	r.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	r.Cells = summarizeBenchCells(r.Runs)
	r.Winners = pickBenchWinners(r.Cells)
	if failure != nil {
		r.Error = failure.Error()
	}
	switch {
	case ctx.Err() != nil:
		r.Status = benchStatusStopped
		return 16
	case failure != nil:
		r.Status = benchStatusFailed
		return 2
	}
	r.Status = benchStatusCompleted
	code := 0
	for _, row := range r.Runs {
		switch row.ByteCheck {
		case benchCheckMismatch:
			return 1
		case benchCheckNotRun:
			code = 2
		}
	}
	return code
}

func (r *benchReport) write(path string) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return statedir.WriteFileAtomic(path, append(data, '\n'), 0o644)
}

func loadBenchReport(path string) (*benchReport, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r benchReport
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("parse bench report %s: %w", path, err)
	}
	if r.SchemaVersion < 1 || r.SchemaVersion > benchReportSchemaVersion {
		return nil, fmt.Errorf("unsupported bench report schemaVersion %d", r.SchemaVersion)
	}
	return &r, nil
}
