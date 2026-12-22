//go:build darwin

package service

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	mfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1"
)

var darwinDirBufPool = sync.Pool{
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
	return "/", "Macintosh HD"
}

func listLogicalDrives(_ time.Duration) []*mfv1.FsEntry {
	out := []*mfv1.FsEntry{
		{
			Name:      "Macintosh HD",
			Path:      "/",
			Kind:      mfv1.FsEntryKind_FS_ENTRY_KIND_DRIVE,
			TypeLabel: "本地磁盘",
		},
	}
	if entries, err := os.ReadDir("/Volumes"); err == nil {
		for _, e := range entries {
			name := e.Name()
			if name == "Macintosh HD" {
				continue
			}
			p := filepath.Join("/Volumes", name)
			if st, sErr := os.Stat(p); sErr == nil && st.IsDir() {
				out = append(out, &mfv1.FsEntry{
					Name:      name,
					Path:      p,
					Kind:      mfv1.FsEntryKind_FS_ENTRY_KIND_DRIVE,
					TypeLabel: "挂载卷",
				})
			}
		}
	}
	return out
}

// fastReadDirectoryNative uses raw `__getdirentries64` (`syscall.ReadDirent`) on macOS APFS with a pooled 64 KiB buffer.
func fastReadDirectoryNative(dirPath string) ([]*mfv1.FsEntry, bool, error) {
	clean := strings.TrimSpace(dirPath)
	if clean == "" {
		clean = "/"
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

	bufPtr := darwinDirBufPool.Get().(*[]byte)
	buf := *bufPtr
	defer darwinDirBufPool.Put(bufPtr)

	out := make([]*mfv1.FsEntry, 0, 64)
	for {
		n, rErr := syscall.ReadDirent(fd, buf)
		if rErr != nil {
			if rErr == syscall.EINTR {
				continue
			}
			return nil, false, rErr
		}
		if n <= 0 {
			break
		}

		pos := 0
		for pos+21 <= n {
			ino := binary.LittleEndian.Uint64(buf[pos : pos+8])
			reclen := int(binary.LittleEndian.Uint16(buf[pos+16 : pos+18]))
			namlen := int(binary.LittleEndian.Uint16(buf[pos+18 : pos+20]))
			if reclen < 21 || pos+reclen > n {
				break
			}
			dType := buf[pos+20]
			if ino == 0 || namlen == 0 || pos+21+namlen > pos+reclen {
				pos += reclen
				continue
			}
			nameSlice := buf[pos+21 : pos+21+namlen]
			pos += reclen

			if (namlen == 1 && nameSlice[0] == '.') || (namlen == 2 && nameSlice[0] == '.' && nameSlice[1] == '.') {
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
