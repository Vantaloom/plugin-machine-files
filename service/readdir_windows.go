//go:build windows

package service

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	mfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1"
	"vantaloom.dev/sdk/go/arena"
)

const (
	findExInfoBasic       uintptr = 1 // Skips 8.3 cAlternateFileName lookup on NTFS
	findExSearchNameMatch uintptr = 0
	findFirstExLargeFetch uintptr = 0x00000002
)

var (
	modKernel32          = windows.NewLazySystemDLL("kernel32.dll")
	procFindFirstFileExW = modKernel32.NewProc("FindFirstFileExW")
	procFindNextFileW    = modKernel32.NewProc("FindNextFileW")
)

// rawWin32FindDataW matches the exact 592-byte Win32 `WIN32_FIND_DATAW` C ABI
// (note: `windows.Win32finddata` uses `[MAX_PATH-1]uint16` and cannot be passed directly to raw syscalls).
type rawWin32FindDataW struct {
	FileAttributes    uint32
	CreationTime      windows.Filetime
	LastAccessTime    windows.Filetime
	LastWriteTime     windows.Filetime
	FileSizeHigh      uint32
	FileSizeLow       uint32
	Reserved0         uint32
	Reserved1         uint32
	FileName          [windows.MAX_PATH]uint16
	AlternateFileName [14]uint16
}

func findFirstFileExBasicLarge(pattern *uint16, fd *rawWin32FindDataW) (windows.Handle, error) {
	r1, _, e1 := procFindFirstFileExW.Call(
		uintptr(unsafe.Pointer(pattern)),
		findExInfoBasic,
		uintptr(unsafe.Pointer(fd)),
		findExSearchNameMatch,
		0,
		findFirstExLargeFetch,
	)
	handle := windows.Handle(r1)
	if handle == windows.InvalidHandle {
		return windows.InvalidHandle, e1
	}
	return handle, nil
}

func findNextFileRaw(handle windows.Handle, fd *rawWin32FindDataW) error {
	r1, _, e1 := procFindNextFileW.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(fd)),
	)
	if r1 == 0 {
		return e1
	}
	return nil
}

// Pointer-free value record packed into arena.FlatTable during directory scan (0 GC pointer scan!).
type flatDirItem struct {
	nameRef arena.StringRef
	size    uint64
	modMs   int64
	isDir   uint8
}

func platformSeparator() string { return `\` }

func platformRoot() (path string, label string) {
	return "", "此电脑"
}

func isPlatformNotDirError(err error) bool {
	return errors.Is(err, windows.ERROR_DIRECTORY)
}

func listLogicalDrives(timeout time.Duration) []*mfv1.FsEntry {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var out []*mfv1.FsEntry
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		letter := fmt.Sprintf("%c:", 'A'+i)
		driveRoot := letter + `\`

		// Guard against dead/offline SMB network drives hanging GetDriveType or volume probes!
		type driveRes struct {
			dtype uint32
		}
		ch := make(chan driveRes, 1)
		go func(root string) {
			p, err := windows.UTF16PtrFromString(root)
			if err != nil {
				ch <- driveRes{dtype: windows.DRIVE_UNKNOWN}
				return
			}
			ch <- driveRes{dtype: windows.GetDriveType(p)}
		}(driveRoot)

		select {
		case res := <-ch:
			if res.dtype == windows.DRIVE_UNKNOWN || res.dtype == windows.DRIVE_NO_ROOT_DIR {
				continue
			}
			out = append(out, &mfv1.FsEntry{
				Name:      fmt.Sprintf("本地磁盘 (%s)", letter),
				Path:      driveRoot,
				Kind:      mfv1.FsEntryKind_FS_ENTRY_KIND_DRIVE,
				TypeLabel: "本地磁盘",
			})
		case <-time.After(timeout):
			// Offline hung network mount -> isolate and skip without blocking UI!
			continue
		}
	}
	return out
}

// searchPattern is the FindFirstFileEx pattern for everything in dir. Past MAX_PATH the path needs the `\\?\` form,
// which a network share spells `\\?\UNC\server\share`.
func searchPattern(dir string) string {
	pattern := dir
	if !strings.HasSuffix(pattern, `\`) {
		pattern += `\`
	}
	pattern += `*`
	switch {
	case len(pattern) < 240 || strings.HasPrefix(pattern, `\\?\`) || strings.HasPrefix(pattern, `\\.\`):
		return pattern
	case strings.HasPrefix(pattern, `\\`):
		return `\\?\UNC\` + pattern[2:]
	default:
		return `\\?\` + pattern
	}
}

// fastReadDirectoryNative uses Win32 `FindFirstFileEx` with `FindExInfoBasic` (skips 8.3 short-name lookup)
// and `FIND_FIRST_EX_LARGE_FETCH` (kernel-buffered bulk prefetch) with ZERO extra `Stat` syscalls!
func fastReadDirectoryNative(dirPath string) ([]*mfv1.FsEntry, bool, error) {
	trimmed := strings.TrimSpace(dirPath)
	if trimmed == "" {
		return listLogicalDrives(250 * time.Millisecond), true, nil
	}

	cleanDir := cleanPath(trimmed)
	patternPtr, err := windows.UTF16PtrFromString(searchPattern(cleanDir))
	if err != nil {
		return nil, false, err
	}

	var fd rawWin32FindDataW
	handle, err := findFirstFileExBasicLarge(patternPtr, &fd)
	if err != nil {
		if err == windows.ERROR_FILE_NOT_FOUND {
			if st, sErr := os.Stat(cleanDir); sErr == nil && st.IsDir() {
				return []*mfv1.FsEntry{}, true, nil
			}
			return nil, false, nil
		}
		if err == windows.ERROR_PATH_NOT_FOUND {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer windows.FindClose(handle)

	namesArena := arena.NewByteArena(16 * 1024)
	flat := arena.NewFlatTable[flatDirItem](256)

	for {
		name := windows.UTF16ToString(fd.FileName[:])
		if name != "" && name != "." && name != ".." {
			isDir := uint8(0)
			if fd.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
				isDir = 1
			}
			size := (uint64(fd.FileSizeHigh) << 32) | uint64(fd.FileSizeLow)
			modMs := fd.LastWriteTime.Nanoseconds() / int64(time.Millisecond)

			flat.Push(flatDirItem{
				nameRef: namesArena.AppendString(name),
				size:    size,
				modMs:   modMs,
				isDir:   isDir,
			})
		}

		if err := findNextFileRaw(handle, &fd); err != nil {
			if err == windows.ERROR_NO_MORE_FILES {
				break
			}
			return nil, true, err
		}
	}

	prefix := cleanDir
	if !strings.HasSuffix(prefix, `\`) {
		prefix += `\`
	}

	items := flat.Slice()
	out := make([]*mfv1.FsEntry, len(items))
	for i, it := range items {
		name := namesArena.CloneString(it.nameRef)
		fullPath := prefix + name
		if it.isDir == 1 {
			out[i] = &mfv1.FsEntry{
				Name:           name,
				Path:           fullPath,
				Kind:           mfv1.FsEntryKind_FS_ENTRY_KIND_FOLDER,
				ModifiedUnixMs: it.modMs,
				TypeLabel:      "文件夹",
			}
		} else {
			out[i] = &mfv1.FsEntry{
				Name:           name,
				Path:           fullPath,
				Kind:           mfv1.FsEntryKind_FS_ENTRY_KIND_FILE,
				ModifiedUnixMs: it.modMs,
				ByteSize:       it.size,
				TypeLabel:      classifyFileTypeLabel(name),
			}
		}
	}
	return out, true, nil
}
