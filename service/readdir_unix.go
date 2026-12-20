//go:build !windows && !linux && !android && !darwin

package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	mfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1"
)

func platformSeparator() string { return "/" }

func isPlatformNotDirError(err error) bool {
	return errors.Is(err, syscall.ENOTDIR)
}

func platformRoot() (path string, label string) {
	return "/", "/"
}

func listLogicalDrives(_ time.Duration) []*mfv1.FsEntry {
	return []*mfv1.FsEntry{
		{
			Name:      "/",
			Path:      "/",
			Kind:      mfv1.FsEntryKind_FS_ENTRY_KIND_DRIVE,
			TypeLabel: "本地磁盘",
		},
	}
}

func fastReadDirectoryNative(dirPath string) ([]*mfv1.FsEntry, bool, error) {
	clean := strings.TrimSpace(dirPath)
	if clean == "" {
		clean = "/"
	}
	clean = filepath.Clean(clean)
	entries, err := os.ReadDir(clean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}

	out := make([]*mfv1.FsEntry, 0, len(entries))
	for _, d := range entries {
		name := d.Name()
		full := filepath.Join(clean, name)
		info, iErr := d.Info()
		var modMs int64
		var size uint64
		if iErr == nil {
			modMs = info.ModTime().UnixMilli()
			size = uint64(info.Size())
		}
		if d.IsDir() {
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
	return out, true, nil
}
