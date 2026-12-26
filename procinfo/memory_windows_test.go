//go:build windows

package procinfo

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestReadHostMemory_FailedSourceIsAbsent(t *testing.T) {
	refused := errors.New("refused")
	info, err := readHostMemory(memorySources{
		status: func() (memoryStatusEx, error) { return memoryStatusEx{}, refused },
		performance: func() (performanceInformation, error) {
			return performanceInformation{PageSize: 4096, CommitTotal: 3, CommitLimit: 10, KernelPaged: 2}, nil
		},
		pageFiles: func() ([]PageFile, error) { return nil, refused },
	})
	if !errors.Is(err, refused) || !strings.Contains(err.Error(), "physical memory") || !strings.Contains(err.Error(), "page files") {
		t.Fatalf("error does not name the failed readings: %v", err)
	}
	if info.TotalPhysicalBytes != nil || info.AvailablePhysicalBytes != nil || info.LoadPercent != nil || info.PageFileTotals != nil || info.PageFiles != nil {
		t.Fatalf("failed readings are not absent: %+v", info)
	}
	if info.CommitAvailableBytes == nil || *info.CommitAvailableBytes != 7*4096 || *info.KernelPagedBytes != 2*4096 {
		t.Fatalf("unexpected commit figures: %+v", info)
	}

	info, err = readHostMemory(memorySources{
		status:      func() (memoryStatusEx, error) { return memoryStatusEx{TotalPhys: 8}, nil },
		performance: func() (performanceInformation, error) { return performanceInformation{}, refused },
		pageFiles:   func() ([]PageFile, error) { return nil, nil },
	})
	if err == nil || info.CommitTotalBytes != nil || info.HandleCount != nil || info.TotalPhysicalBytes == nil {
		t.Fatalf("unexpected result without performance figures: %+v err=%v", info, err)
	}
	if info.PageFileTotals == nil || info.PageFileTotals.SizeBytes != 0 {
		t.Fatalf("no page file must give zero totals: %+v", info.PageFileTotals)
	}
}

func TestHostMemory_Live(t *testing.T) {
	info, err := HostMemory(context.Background())
	if err != nil {
		t.Fatalf("HostMemory: %v", err)
	}
	if *info.TotalPhysicalBytes == 0 || *info.AvailablePhysicalBytes > *info.TotalPhysicalBytes {
		t.Fatalf("physical memory: %d of %d", *info.AvailablePhysicalBytes, *info.TotalPhysicalBytes)
	}
	if *info.CommitTotalBytes == 0 || *info.CommitLimitBytes < *info.CommitTotalBytes || *info.ProcessCount == 0 {
		t.Fatalf("commit %d of %d, %d processes", *info.CommitTotalBytes, *info.CommitLimitBytes, *info.ProcessCount)
	}
	for _, f := range info.PageFiles {
		if f.Path == "" || f.InUseBytes > f.SizeBytes {
			t.Fatalf("page file: %+v", f)
		}
	}
}

func TestSnapshot_Peaks(t *testing.T) {
	entries, _, err := Snapshot(context.Background(), SnapshotOptions{IncludeDetails: true, PIDFilter: uint32(os.Getpid()), HasPIDFilter: true})
	if err != nil || len(entries) != 1 {
		t.Fatalf("Snapshot: %d entries, %v", len(entries), err)
	}
	e := entries[0]
	if e.PeakWorkingSetBytes == nil || e.PeakPrivateBytes == nil || *e.PeakWorkingSetBytes == 0 || *e.PeakPrivateBytes < *e.PrivateBytes {
		t.Fatalf("peaks missing or below current: %+v", e)
	}
}
