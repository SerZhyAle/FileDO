package vdisk

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"filedo/fsx"
)

func TestResume_VerifyExportAndCopyResumable(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.fdd")
	c, err := Create(context.Background(), CreateOptions{
		Path:        src,
		LogicalSize: 8 << 20,
		Profile:     ProfilePlain,
	})
	if err != nil {
		t.Fatal(err)
	}
	cs := c.Info().ClusterSize
	for i := int64(0); i < 4; i++ {
		if _, err := c.WriteAt(bytes.Repeat([]byte{byte('A' + i)}, int(cs)), i*cs); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}

	// VerifyFrom: interrupt after 2 clusters and resume.
	ro, err := Open(context.Background(), src, nil, OpenRead)
	if err != nil {
		t.Fatal(err)
	}
	ctx1, cancel1 := context.WithCancel(context.Background())
	var doneAt int64
	_, verr := ro.VerifyFrom(ctx1, 0, progressHook(func(done, _ int64) {
		doneAt = done
		if done >= 2 {
			cancel1()
		}
	}), nil)
	if !errors.Is(verr, ErrStopped) {
		t.Fatalf("expected ErrStopped on VerifyFrom, got %v", verr)
	}
	rep, err := ro.VerifyFrom(context.Background(), doneAt, nil, nil)
	if err != nil || rep.ClustersRead != rep.AllocatedClusters {
		t.Fatalf("VerifyFrom resume failed: rep=%+v err=%v", rep, err)
	}

	// ExportRawResumable: interrupt mid-stream keeping partial, then finish.
	expDst := filepath.Join(dir, "vol.img")
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if _, eerr := ro.ExportRawResumable(ctx2, expDst, RawFormImage, ExportRawOptions{KeepPartialOnStop: true}); !errors.Is(eerr, ErrStopped) {
		t.Fatalf("expected ErrStopped on ExportRawResumable, got %v", eerr)
	}
	if _, err := ro.ExportRawResumable(context.Background(), expDst, RawFormImage, ExportRawOptions{}); err != nil {
		t.Fatalf("ExportRawResumable finish failed: %v", err)
	}
	_ = ro.Close()

	// CopyWith / SealWith with StartCluster + KeepPartialOnStop.
	cloneDst := filepath.Join(dir, "clone.fdd")
	ctx3, cancel3 := context.WithCancel(context.Background())
	var cpNext int64
	var cpCopied bool
	cerr := CopyWith(ctx3, CopyOptions{
		Src:               src,
		Dst:               cloneDst,
		KeepPartialOnStop: true,
		Progress: progressHook(func(done, _ int64) {
			if done >= 2 {
				cancel3()
			}
		}),
		OnCheckpoint: func(next int64, copied bool) {
			cpNext = next
			cpCopied = copied
		},
	})
	if !errors.Is(cerr, ErrStopped) || cpNext == 0 {
		t.Fatalf("expected ErrStopped with checkpoint > 0, got err=%v next=%d", cerr, cpNext)
	}
	if _, err := os.Stat(cloneDst + fsx.PartialSuffix); err != nil {
		t.Fatalf("expected partial container preserved, got %v", err)
	}
	if err := CopyWith(context.Background(), CopyOptions{
		Src:          src,
		Dst:          cloneDst,
		StartCluster: cpNext,
		PriorCopied:  cpCopied,
	}); err != nil {
		t.Fatalf("resumed CopyWith failed: %v", err)
	}
}

type progressHook func(done, total int64)

func (f progressHook) Progress(done, total int64) { f(done, total) }
