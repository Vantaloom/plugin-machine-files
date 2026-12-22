//go:build linux || android

package service

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	mfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1"
)

var linuxDirBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 64*1024)
		return &b
	},
}

func platformSeparator() string { return "/" }

func isPlatformNotDirError(err error) bool {
	return errors.Is(err, syscall.ENOTDIR)
}

func platformRoot() (path string, label string) {
	if runtime.GOOS == "android" {
		if st, err := os.Stat("/storage/emulated/0"); err == nil && st.IsDir() {
			return "/storage/emulated/0", "内部存储"
		}
	}
	return "/", "/"
}

func listLogicalDrives(_ time.Duration) []*mfv1.FsEntry {
	var out []*mfv1.FsEntry
	if runtime.GOOS == "android" {
		if st, err := os.Stat("/storage/emulated/0"); err == nil && st.IsDir() {
			out = append(out, &mfv1.FsEntry{
				Name:      "内部共享存储 (/storage/emulated/0)",
				Path:      "/storage/emulated/0",
				Kind:      mfv1.FsEntryKind_FS_ENTRY_KIND_DRIVE,
				TypeLabel: "内部存储",
			})
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			out = append(out, &mfv1.FsEntry{
				Name:      "应用沙箱目录 (" + home + ")",
				Path:      home,
				Kind:      mfv1.FsEntryKind_FS_ENTRY_KIND_DRIVE,
				TypeLabel: "本地磁盘",
			})
		}
	}
	out = append(out, &mfv1.FsEntry{
		Name:      "/",
		Path:      "/",
		Kind:      mfv1.FsEntryKind_FS_ENTRY_KIND_DRIVE,
		TypeLabel: "根文件系统",
	})

	for _, mountBase := range []string{"/mnt", "/media"} {
		entries, err := os.ReadDir(mountBase)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			p := filepath.Join(mountBase, e.Name())
			out = append(out, &mfv1.FsEntry{
				Name:      e.Name() + " (" + p + ")",
				Path:      p,
				Kind:      mfv1.FsEntryKind_FS_ENTRY_KIND_DRIVE,
				TypeLabel: "挂载卷",
			})
		}
	}
	return out
}

// fastReadDirectoryNative uses raw `SYS_GETDENTS64` (`syscall.Getdents`) on Linux/Android with a pooled 64 KiB buffer.
func fastReadDirectoryNative(dirPath string) ([]*mfv1.FsEntry, bool, error) {
	clean := strings.TrimSpace(dirPath)
	if clean == "" {
		clean, _ = platformRoot()
	}
	clean = filepath.Clean(clean)

	fd, err := syscall.Open(clean, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) || os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer syscall.Close(fd)

	bufPtr := linuxDirBufPool.Get().(*[]byte)
	buf := *bufPtr
	defer linuxDirBufPool.Put(bufPtr)

	out := make([]*mfv1.FsEntry, 0, 64)
	for {
		n, gErr := syscall.Getdents(fd, buf)
		if gErr != nil {
			if gErr == syscall.EINTR {
				continue
			}
			return nil, false, gErr
		}
		if n <= 0 {
			break
		}

		pos := 0
		for pos+19 <= n {
			reclen := int(binary.LittleEndian.Uint16(buf[pos+16 : pos+18]))
			if reclen < 19 || pos+reclen > n {
				break
			}
			dType := buf[pos+18]
			nameSlice := buf[pos+19 : pos+reclen]
			if nul := bytes.IndexByte(nameSlice, 0); nul >= 0 {
				nameSlice = nameSlice[:nul]
			}
			pos += reclen

			if len(nameSlice) == 0 || (len(nameSlice) == 1 && nameSlice[0] == '.') || (len(nameSlice) == 2 && nameSlice[0] == '.' && nameSlice[1] == '.') {
				continue
			}
			name := string(nameSlice)
			full := filepath.Join(clean, name)

			isDir := dType == syscall.DT_DIR
			var modMs int64
			var size uint64
			if st, sErr := os.Stat(full); sErr == nil {
				isDir = st.IsDir()
				modMs = st.ModTime().UnixMilli()
				size = uint64(st.Size())
			}

			if isDir {
				out = append(out, &mfv1.FsEntry{
					Name:           name,
					Path:           full,
					Kind:           mfv1.FsEntryKind_FS_ENTRY_KIND_FOLDER,
					ModifiedUnixMs: modMs,
					TypeLabel:      "文件夹",
				})
			} else {
				out = append(out, &mfv1.FsEntry{
					Name:           name,
					Path:           full,
					Kind:           mfv1.FsEntryKind_FS_ENTRY_KIND_FILE,
					ModifiedUnixMs: modMs,
					ByteSize:       size,
					TypeLabel:      classifyFileTypeLabel(name),
				})
			}
		}
	}
	return out, true, nil
}
