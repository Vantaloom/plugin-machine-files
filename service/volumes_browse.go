// Package service implements `MachineFilesService` with timeout-isolated, semaphore-bounded directory enumeration
// and strict path-traversal / reserved-device-name security guards.
package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	mfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1"
	"vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1/machine_filesv1connect"
	"vantaloom.dev/sdk/go/node"
)

const (
	defaultEnumTimeout       = 2500 * time.Millisecond
	DefaultMaxReadDirWorkers = 16
	MaxMachineDedupEntries   = 2048
)

var (
	ErrInvalidEntryName = errors.New("machine-files: invalid or unsafe file/folder name")
	ErrEnumTimeout      = errors.New("machine-files: directory enumeration timed out (offline/hung mount)")
)

var typeByExt = map[string]string{
	"md": "Markdown 源文件", "ts": "TypeScript 文件", "tsx": "TypeScript 文件",
	"js": "JavaScript 文件", "mjs": "JavaScript 模块", "json": "JSON 源文件",
	"jsonl": "JSONL 文件", "yaml": "YAML 文件", "yml": "YAML 文件",
	"go": "Go 源文件", "work": "WORK 文件", "proto": "Protobuf 契约",
	"py": "Python 文件", "rs": "Rust 源文件", "css": "CSS 样式表",
	"html": "HTML 文档", "svg": "SVG 矢量图", "png": "PNG 图像",
	"jpg": "JPEG 图像", "jpeg": "JPEG 图像", "webp": "WebP 图像",
	"pdf": "PDF 文档", "zip": "压缩归档文件", "exe": "应用程序",
}

func classifyFileTypeLabel(name string) string {
	if strings.HasPrefix(name, ".") && !strings.Contains(name[1:], ".") {
		return "文件"
	}
	idx := strings.LastIndexByte(name, '.')
	if idx < 0 || idx == len(name)-1 {
		return "文件"
	}
	ext := strings.ToLower(name[idx+1:])
	if label, ok := typeByExt[ext]; ok {
		return label
	}
	return strings.ToUpper(ext) + " 文件"
}

// cleanPath normalizes a path the user typed or a client sent. A bare drive such as `C:` means its root: left alone,
// Windows resolves it to the directory this process happens to be in on that drive.
func cleanPath(raw string) string {
	p := strings.TrimSpace(raw)
	if vol := filepath.VolumeName(p); len(vol) == 2 && vol == p {
		return vol + `\`
	}
	return filepath.Clean(p)
}

// ReadDirFunc allows injecting slow/hung/failing mock mounts during Chaos Monkey tests.
type ReadDirFunc func(dirPath string) ([]*mfv1.FsEntry, bool, error)

// Handler implements `machine_filesv1connect.MachineFilesServiceHandler`.
type Handler struct {
	machine_filesv1connect.UnimplementedMachineFilesServiceHandler

	nodeID      string
	enumTimeout time.Duration
	readDirFn   ReadDirFunc
	readDirSem  chan struct{}
	homeDirFn   func() (string, error)

	favorites *favoritesStore

	dedupMu     sync.Mutex
	dedupCreate *boundedDedupMap[*mfv1.FsEntry]
	dedupRename *boundedDedupMap[*mfv1.RenameEntryResponse]
}

func NewHandler() *Handler {
	return &Handler{
		nodeID:      node.LocalID,
		enumTimeout: defaultEnumTimeout,
		readDirFn:   fastReadDirectoryNative,
		readDirSem:  make(chan struct{}, DefaultMaxReadDirWorkers),
		homeDirFn:   os.UserHomeDir,
		favorites:   &favoritesStore{},
		dedupCreate: newBoundedDedupMap[*mfv1.FsEntry](MaxMachineDedupEntries),
		dedupRename: newBoundedDedupMap[*mfv1.RenameEntryResponse](MaxMachineDedupEntries),
	}
}

func NewHandlerWithDataDir(dataDir string) *Handler {
	h := NewHandler()
	if strings.TrimSpace(dataDir) != "" {
		h.favorites = loadFavorites(filepath.Join(dataDir, "config", "machine-favorites.json"))
	}
	return h
}

func NewHandlerWithCustomReader(timeout time.Duration, fn ReadDirFunc) *Handler {
	return NewHandlerWithWorkerLimit(timeout, DefaultMaxReadDirWorkers, fn)
}

func NewHandlerWithWorkerLimit(timeout time.Duration, maxWorkers int, fn ReadDirFunc) *Handler {
	h := NewHandler()
	if timeout > 0 {
		h.enumTimeout = timeout
	}
	if maxWorkers > 0 {
		h.readDirSem = make(chan struct{}, maxWorkers)
	}
	if fn != nil {
		h.readDirFn = fn
	}
	return h
}

// SetNodeID configures this machine's canonical node ID for GetMachineMeta & FsEntry responses.
func (h *Handler) SetNodeID(nodeID string) {
	if trimmed := strings.TrimSpace(nodeID); trimmed != "" {
		h.nodeID = trimmed
	}
}

func (h *Handler) effectiveNodeID() string {
	if trimmed := strings.TrimSpace(h.nodeID); trimmed != "" {
		return trimmed
	}
	return node.LocalID
}

// SetHomeDirResolver overrides `os.UserHomeDir` (used in unit tests to verify fail-fast home resolution errors).
func (h *Handler) SetHomeDirResolver(fn func() (string, error)) {
	if fn != nil {
		h.homeDirFn = fn
	}
}

func connectCodeFromCtx(err error) connect.Code {
	if errors.Is(err, context.DeadlineExceeded) {
		return connect.CodeDeadlineExceeded
	}
	return connect.CodeCanceled
}

func connectCodeFromDirErr(err error) connect.Code {
	if os.IsPermission(err) || errors.Is(err, fs.ErrPermission) {
		return connect.CodePermissionDenied
	}
	if os.IsNotExist(err) || errors.Is(err, fs.ErrNotExist) {
		return connect.CodeNotFound
	}
	if isPlatformNotDirError(err) {
		return connect.CodeFailedPrecondition
	}
	return connect.CodeInternal
}

func (h *Handler) GetMachineMeta(_ context.Context, _ *connect.Request[mfv1.GetMachineMetaRequest]) (*connect.Response[mfv1.GetMachineMetaResponse], error) {
	homeFn := h.homeDirFn
	if homeFn == nil {
		homeFn = os.UserHomeDir
	}
	home, err := homeFn()
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("machine-files: resolve user home directory: %w", err))
	}
	home = strings.TrimSpace(home)
	if home == "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("machine-files: user home directory is empty"))
	}

	sep := platformSeparator()
	rootPath, rootLabel := platformRoot()

	var places []*mfv1.FsPlace
	homeLabel := "主目录"
	if runtime.GOOS == "windows" {
		homeLabel = "主文件夹"
	}
	places = append(places, &mfv1.FsPlace{
		Id: "home", Label: homeLabel, Path: home, Icon: "home",
		Section: mfv1.PlaceSection_PLACE_SECTION_TOP,
	})

	quickCandidates := []struct {
		id, label, path, icon string
	}{
		{"desktop", "桌面", filepath.Join(home, "Desktop"), "desktop"},
		{"downloads", "下载", filepath.Join(home, "Downloads"), "downloads"},
		{"documents", "文档", filepath.Join(home, "Documents"), "documents"},
		{"pictures", "图片", filepath.Join(home, "Pictures"), "pictures"},
		{"home-projects", "Projects", filepath.Join(home, "Projects"), "folder"},
	}
	seenPaths := map[string]bool{strings.ToLower(filepath.Clean(home)): true}
	for _, qc := range quickCandidates {
		if st, sErr := os.Stat(qc.path); sErr == nil && st.IsDir() {
			seenPaths[strings.ToLower(filepath.Clean(qc.path))] = true
			places = append(places, &mfv1.FsPlace{
				Id: qc.id, Label: qc.label, Path: qc.path, Icon: qc.icon, Pinned: true,
				Section: mfv1.PlaceSection_PLACE_SECTION_QUICK,
			})
		}
	}

	for _, fav := range h.favorites.list() {
		cleanP := strings.ToLower(filepath.Clean(fav.Path))
		if seenPaths[cleanP] {
			continue
		}
		seenPaths[cleanP] = true
		icon := fav.Icon
		if icon == "" {
			icon = "folder"
		}
		places = append(places, &mfv1.FsPlace{
			Id: fav.ID, Label: fav.Label, Path: fav.Path, Icon: icon, Pinned: true,
			Section: mfv1.PlaceSection_PLACE_SECTION_QUICK,
		})
	}

	for _, drv := range listLogicalDrives(250 * time.Millisecond) {
		places = append(places, &mfv1.FsPlace{
			Id:      "drive-" + strings.ToLower(strings.TrimRight(drv.Path, `\/:`)),
			Label:   drv.Name,
			Path:    drv.Path,
			Icon:    "drive",
			Section: mfv1.PlaceSection_PLACE_SECTION_DRIVES,
		})
	}

	return connect.NewResponse(&mfv1.GetMachineMetaResponse{
		OsArch:    runtime.GOOS + "/" + runtime.GOARCH,
		Separator: sep,
		HomePath:  home,
		RootPath:  rootPath,
		RootLabel: rootLabel,
		Places:    places,
		NodeId:    h.effectiveNodeID(),
	}), nil
}

func (h *Handler) ListDirectory(ctx context.Context, req *connect.Request[mfv1.ListDirectoryRequest]) (*connect.Response[mfv1.ListDirectoryResponse], error) {
	type resTuple struct {
		entries []*mfv1.FsEntry
		exists  bool
		err     error
	}
	targetPath := req.Msg.Path
	timer := time.NewTimer(h.enumTimeout)
	defer timer.Stop()

	// Bound concurrent kernel ReadDir workers so hung SMB/FUSE/NFS mounts never leak unbounded OS threads.
	select {
	case h.readDirSem <- struct{}{}:
	case <-ctx.Done():
		return nil, connect.NewError(connectCodeFromCtx(ctx.Err()), ctx.Err())
	case <-timer.C:
		return nil, connect.NewError(connect.CodeDeadlineExceeded, fmt.Errorf("%w (worker pool saturated): %s", ErrEnumTimeout, targetPath))
	}

	ch := make(chan resTuple, 1)
	go func() {
		defer func() { <-h.readDirSem }()
		entries, exists, err := h.readDirFn(targetPath)
		ch <- resTuple{entries: entries, exists: exists, err: err}
	}()

	select {
	case <-ctx.Done():
		return nil, connect.NewError(connectCodeFromCtx(ctx.Err()), ctx.Err())
	case <-timer.C:
		return nil, connect.NewError(connect.CodeDeadlineExceeded, fmt.Errorf("%w: %s", ErrEnumTimeout, targetPath))
	case out := <-ch:
		if out.err != nil {
			return nil, connect.NewError(connectCodeFromDirErr(out.err), out.err)
		}
		if !out.exists {
			return connect.NewResponse(&mfv1.ListDirectoryResponse{
				Exists:   false,
				PageMeta: &commonv1.PageMeta{TotalCount: 0},
			}), nil
		}

		all := out.entries
		total := uint64(len(all))

		start := 0
		limit := len(all)
		if req.Msg.Page != nil && req.Msg.Page.Limit > 0 {
			limit = int(req.Msg.Page.Limit)
			if req.Msg.Page.Cursor != "" {
				if parsed, pErr := strconv.Atoi(req.Msg.Page.Cursor); pErr == nil && parsed >= 0 {
					start = parsed
				}
			}
		}
		if start > len(all) {
			start = len(all)
		}
		end := start + limit
		hasMore := false
		nextCursor := ""
		if end < len(all) {
			hasMore = true
			nextCursor = strconv.Itoa(end)
		} else {
			end = len(all)
		}

		nID := h.effectiveNodeID()
		pageEntries := all[start:end]
		for _, e := range pageEntries {
			if e == nil {
				continue
			}
			if e.NodeId == "" {
				e.NodeId = nID
			}
			// File names are not always valid Unicode, protobuf strings must be: one such name would fail the listing.
			e.Name = strings.ToValidUTF8(e.Name, "\uFFFD")
			e.Path = strings.ToValidUTF8(e.Path, "\uFFFD")
		}

		return connect.NewResponse(&mfv1.ListDirectoryResponse{
			Exists: true,
			PageMeta: &commonv1.PageMeta{
				NextCursor: nextCursor,
				HasMore:    hasMore,
				HasEarlier: start > 0,
				TotalCount: total,
			},
			Entries: pageEntries,
		}), nil
	}
}
