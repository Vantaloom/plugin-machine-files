package service_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"vantaloom.dev/plugins/machine-files/service"
	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	mfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1"
)

func TestExtremeLargeDirectoryEnumerationAndCRUD(t *testing.T) {
	dir := t.TempDir()
	const fileCount = 10_000

	// Populate 10,000 real files on NTFS concurrently to benchmark authentic `FindFirstFileEx LARGE_FETCH`!
	var wg sync.WaitGroup
	const workers = 32
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := id; i < fileCount; i += workers {
				fname := filepath.Join(dir, fmt.Sprintf("item-%06d.ts", i))
				f, err := os.Create(fname)
				if err != nil {
					t.Errorf("create %s: %v", fname, err)
					return
				}
				_ = f.Close()
			}
		}(w)
	}
	wg.Wait()

	h := service.NewHandler()
	ctx := context.Background()

	t0 := time.Now()
	res, err := h.ListDirectory(ctx, connect.NewRequest(&mfv1.ListDirectoryRequest{
		Path: dir,
	}))
	elapsed := time.Since(t0)
	if err != nil {
		t.Fatalf("ListDirectory failed: %v", err)
	}
	if !res.Msg.Exists || res.Msg.PageMeta.TotalCount != fileCount || len(res.Msg.Entries) != fileCount {
		t.Fatalf("expected %d entries, got exists=%v total=%d len=%d", fileCount, res.Msg.Exists, res.Msg.PageMeta.TotalCount, len(res.Msg.Entries))
	}
	t.Logf("Enumerated %d real NTFS files via FindFirstFileEx LARGE_FETCH in %v (projected 100k = %v)", fileCount, elapsed, elapsed*10)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("directory enumeration too slow: %v > 500ms", elapsed)
	}

	// Verify cursor pagination + total_count accuracy
	paged, err := h.ListDirectory(ctx, connect.NewRequest(&mfv1.ListDirectoryRequest{
		Path: dir,
		Page: &commonv1.PageRequest{Cursor: "100", Limit: 50},
	}))
	if err != nil || paged.Msg.PageMeta.TotalCount != fileCount || len(paged.Msg.Entries) != 50 || !paged.Msg.PageMeta.HasMore || !paged.Msg.PageMeta.HasEarlier {
		t.Fatalf("pagination mismatch: meta=%+v len=%d err=%v", paged.Msg.PageMeta, len(paged.Msg.Entries), err)
	}

	// Verify CreateDirectory auto-deduplication ("新建文件夹" -> "新建文件夹 (2)") & CommandId idempotency
	mk1, err := h.CreateDirectory(ctx, connect.NewRequest(&mfv1.CreateDirectoryRequest{
		Meta:    &commonv1.CommandMeta{CommandId: "mk-1"},
		DirPath: dir,
		Name:    "新建文件夹",
	}))
	if err != nil || mk1.Msg.Entry.Name != "新建文件夹" {
		t.Fatalf("first mkdir failed: %+v err=%v", mk1, err)
	}
	// Duplicate CommandId returns exact first result without creating "(2)"!
	mk1Dup, err := h.CreateDirectory(ctx, connect.NewRequest(&mfv1.CreateDirectoryRequest{
		Meta:    &commonv1.CommandMeta{CommandId: "mk-1"},
		DirPath: dir,
		Name:    "新建文件夹",
	}))
	if err != nil || mk1Dup.Msg.Entry.Name != "新建文件夹" {
		t.Fatalf("idempotent mkdir failed: %+v err=%v", mk1Dup, err)
	}
	// Distinct CommandId with colliding name increments to "新建文件夹 (2)"
	mk2, err := h.CreateDirectory(ctx, connect.NewRequest(&mfv1.CreateDirectoryRequest{
		Meta:    &commonv1.CommandMeta{CommandId: "mk-2"},
		DirPath: dir,
		Name:    "新建文件夹",
	}))
	if err != nil || mk2.Msg.Entry.Name != "新建文件夹 (2)" {
		t.Fatalf("expected auto-suffixed '新建文件夹 (2)', got %+v err=%v", mk2, err)
	}

	// Verify RenameEntry & conflict protection
	renConflict, err := h.RenameEntry(ctx, connect.NewRequest(&mfv1.RenameEntryRequest{
		Path:    mk2.Msg.Entry.Path,
		NewName: "新建文件夹",
	}))
	if err != nil || !renConflict.Msg.Conflict {
		t.Fatalf("expected conflict=true when renaming onto existing folder, got %+v err=%v", renConflict, err)
	}
	renOK, err := h.RenameEntry(ctx, connect.NewRequest(&mfv1.RenameEntryRequest{
		Path:    mk2.Msg.Entry.Path,
		NewName: "已改名目录",
	}))
	if err != nil || renOK.Msg.Conflict || renOK.Msg.Entry.Name != "已改名目录" {
		t.Fatalf("expected successful rename, got %+v err=%v", renOK, err)
	}
}

func TestMachineFilesSecurityTraversalReservedNamesAndHungMountChaos(t *testing.T) {
	dir := t.TempDir()
	h := service.NewHandler()
	ctx := context.Background()

	// 1. Reject path traversal, slashes, colons, NUL bytes, trailing dots, and Windows reserved device names!
	maliciousNames := []string{
		"..",
		"../escape",
		`sub\escape`,
		"C:drive",
		"bad\x00null",
		"trailing.",
		"CON",
		"nul.txt",
		"com1",
		"LPT9.log",
	}
	for _, bad := range maliciousNames {
		if _, err := h.CreateDirectory(ctx, connect.NewRequest(&mfv1.CreateDirectoryRequest{
			DirPath: dir,
			Name:    bad,
		})); err == nil {
			t.Fatalf("SECURITY FAILURE: malicious folder name %q was accepted!", bad)
		}
	}

	// 2. Chaos: Simulate an offline/hung network SMB mount that blocks forever in kernel I/O ->
	// Handler MUST isolate and abort within enumTimeout (60ms) without hanging!
	blockForever := make(chan struct{})
	defer close(blockForever)
	hungHandler := service.NewHandlerWithCustomReader(60*time.Millisecond, func(_ string) ([]*mfv1.FsEntry, bool, error) {
		<-blockForever
		return nil, false, nil
	})

	t0 := time.Now()
	_, err := hungHandler.ListDirectory(ctx, connect.NewRequest(&mfv1.ListDirectoryRequest{
		Path: `Z:\hung-smb-share`,
	}))
	took := time.Since(t0)
	if err == nil || connect.CodeOf(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("expected CodeDeadlineExceeded on hung mount, got %v", err)
	}
	if took > 500*time.Millisecond {
		t.Fatalf("hung mount isolation took too long: %v", took)
	}
}

func TestMachineFilesPermissionErrorsHomeDirFailFastBoundedDedupAndSemaphore(t *testing.T) {
	ctx := context.Background()

	// 1. ListDirectory MUST return CodePermissionDenied on permission errors (never fake 200 OK!)
	permHandler := service.NewHandlerWithCustomReader(500*time.Millisecond, func(_ string) ([]*mfv1.FsEntry, bool, error) {
		return nil, false, fmt.Errorf("open restricted volume: %w", fs.ErrPermission)
	})
	if _, err := permHandler.ListDirectory(ctx, connect.NewRequest(&mfv1.ListDirectoryRequest{Path: `C:\System Volume Information`})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("expected CodePermissionDenied, got %v", err)
	}

	// ListDirectory surfaces CodeNotFound on os.ErrNotExist and CodeInternal on I/O errors
	notFoundHandler := service.NewHandlerWithCustomReader(500*time.Millisecond, func(_ string) ([]*mfv1.FsEntry, bool, error) {
		return nil, false, os.ErrNotExist
	})
	if _, err := notFoundHandler.ListDirectory(ctx, connect.NewRequest(&mfv1.ListDirectoryRequest{Path: "/missing"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("expected CodeNotFound, got %v", err)
	}

	ioErrHandler := service.NewHandlerWithCustomReader(500*time.Millisecond, func(_ string) ([]*mfv1.FsEntry, bool, error) {
		return nil, false, errors.New("i/o read error")
	})
	if _, err := ioErrHandler.ListDirectory(ctx, connect.NewRequest(&mfv1.ListDirectoryRequest{Path: "/io-broken"})); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("expected CodeInternal, got %v", err)
	}

	// Native reader on a regular file path returns CodeFailedPrecondition (not a directory)
	tmpFile := filepath.Join(t.TempDir(), "plain-file.txt")
	if err := os.WriteFile(tmpFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	nativeHandler := service.NewHandler()
	if _, err := nativeHandler.ListDirectory(ctx, connect.NewRequest(&mfv1.ListDirectoryRequest{Path: tmpFile})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("expected CodeFailedPrecondition when calling ListDirectory on regular file, got %v", err)
	}

	// 2. GetMachineMeta MUST fail fast when UserHomeDir fails (never falling back to C:\ or /)
	badHomeHandler := service.NewHandler()
	badHomeHandler.SetHomeDirResolver(func() (string, error) {
		return "", errors.New("HOME environment variable unset")
	})
	if _, err := badHomeHandler.GetMachineMeta(ctx, connect.NewRequest(&mfv1.GetMachineMetaRequest{})); err == nil {
		t.Fatalf("expected GetMachineMeta to fail when UserHomeDir fails, got nil")
	}

	// 3. Bounded dedupCreate & dedupRename FIFO eviction at MaxMachineDedupEntries (2048)
	dedupDir := t.TempDir()
	dh := service.NewHandler()
	totalOps := service.MaxMachineDedupEntries + 120
	for i := 0; i < totalOps; i++ {
		subParent := filepath.Join(dedupDir, fmt.Sprintf("b-%d", i/64))
		_ = os.MkdirAll(subParent, 0o755)
		mkRes, err := dh.CreateDirectory(ctx, connect.NewRequest(&mfv1.CreateDirectoryRequest{
			Meta:    &commonv1.CommandMeta{CommandId: fmt.Sprintf("mk-%d", i)},
			DirPath: subParent,
			Name:    fmt.Sprintf("d-%d", i),
		}))
		if err != nil {
			t.Fatalf("CreateDirectory %d failed: %v", i, err)
		}
		_, err = dh.RenameEntry(ctx, connect.NewRequest(&mfv1.RenameEntryRequest{
			Meta:    &commonv1.CommandMeta{CommandId: fmt.Sprintf("ren-%d", i)},
			Path:    mkRes.Msg.Entry.Path,
			NewName: fmt.Sprintf("r-%d", i),
		}))
		if err != nil {
			t.Fatalf("RenameEntry %d failed: %v", i, err)
		}
	}
	cCnt, rCnt := dh.DedupCounts()
	if cCnt != service.MaxMachineDedupEntries || rCnt != service.MaxMachineDedupEntries {
		t.Fatalf("expected DedupCounts=(%d,%d), got (%d,%d)",
			service.MaxMachineDedupEntries, service.MaxMachineDedupEntries, cCnt, rCnt)
	}

	// 4. Bounded concurrent ReadDir semaphore prevents unbounded worker goroutines/OS threads on hung mounts
	const workerCap = 2
	releaseWorkers := make(chan struct{})
	defer close(releaseWorkers)

	var activeWorkers, peakWorkers atomic.Int32
	semHandler := service.NewHandlerWithWorkerLimit(70*time.Millisecond, workerCap, func(_ string) ([]*mfv1.FsEntry, bool, error) {
		cur := activeWorkers.Add(1)
		for {
			prev := peakWorkers.Load()
			if cur <= prev || peakWorkers.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer activeWorkers.Add(-1)
		<-releaseWorkers
		return nil, false, nil
	})

	var wg sync.WaitGroup
	errs := make([]error, 10)
	for i := 0; i < len(errs); i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			reqCtx := ctx
			if idx == len(errs)-1 {
				var cancel context.CancelFunc
				reqCtx, cancel = context.WithTimeout(ctx, 20*time.Millisecond)
				defer cancel()
			}
			_, errs[idx] = semHandler.ListDirectory(reqCtx, connect.NewRequest(&mfv1.ListDirectoryRequest{
				Path: `Z:\hung-share`,
			}))
		}(i)
	}
	wg.Wait()

	for i, e := range errs {
		if connect.CodeOf(e) != connect.CodeDeadlineExceeded {
			t.Fatalf("request %d expected CodeDeadlineExceeded, got %v", i, e)
		}
	}
	if peak := peakWorkers.Load(); peak > workerCap {
		t.Fatalf("ReadDir worker semaphore breached: peak=%d > cap=%d", peak, workerCap)
	}
}
