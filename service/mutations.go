package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"connectrpc.com/connect"

	mfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1"
	"vantaloom.dev/sdk/go/fsutil"
)

type boundedDedupMap[V any] struct {
	max   int
	items map[string]V
	ring  []string
	head  int
}

func newBoundedDedupMap[V any](maxEntries int) *boundedDedupMap[V] {
	if maxEntries <= 0 {
		maxEntries = MaxMachineDedupEntries
	}
	return &boundedDedupMap[V]{
		max:   maxEntries,
		items: make(map[string]V),
	}
}

func (m *boundedDedupMap[V]) get(key string) (V, bool) {
	v, ok := m.items[key]
	return v, ok
}

func (m *boundedDedupMap[V]) put(key string, val V) {
	if _, exists := m.items[key]; exists {
		m.items[key] = val
		return
	}
	if len(m.ring) < m.max {
		m.ring = append(m.ring, key)
	} else {
		evict := m.ring[m.head]
		delete(m.items, evict)
		m.ring[m.head] = key
		m.head = (m.head + 1) % m.max
	}
	m.items[key] = val
}

func (m *boundedDedupMap[V]) len() int {
	return len(m.items)
}

// DedupCounts returns the current sizes of `(dedupCreate, dedupRename)` caches (each bounded by MaxMachineDedupEntries).
func (h *Handler) DedupCounts() (createCount int, renameCount int) {
	h.dedupMu.Lock()
	defer h.dedupMu.Unlock()
	return h.dedupCreate.len(), h.dedupRename.len()
}

// ValidateLeafName strictly verifies that name is a single safe path segment without path traversal,
// NUL/control bytes, illegal OS characters, or Windows reserved device names.
func ValidateLeafName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if err := fsutil.ValidateLeafName(trimmed); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidEntryName, err)
	}
	return trimmed, nil
}

func (h *Handler) CreateDirectory(_ context.Context, req *connect.Request[mfv1.CreateDirectoryRequest]) (*connect.Response[mfv1.CreateDirectoryResponse], error) {
	cmdID := ""
	if req.Msg.Meta != nil {
		cmdID = req.Msg.Meta.CommandId
	}
	if cmdID != "" {
		h.dedupMu.Lock()
		if prev, ok := h.dedupCreate.get(cmdID); ok {
			h.dedupMu.Unlock()
			return connect.NewResponse(&mfv1.CreateDirectoryResponse{Entry: prev}), nil
		}
		h.dedupMu.Unlock()
	}

	cleanBaseName, err := ValidateLeafName(req.Msg.Name)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	if strings.TrimSpace(req.Msg.DirPath) == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("cannot mkdir at virtual drive root"))
	}
	dir := cleanPath(req.Msg.DirPath)

	// Match frontend contract: if `name` is taken, automatically try `name (2)`, `name (3)`, ...
	var chosenName string
	var chosenPath string
	for n := 1; n <= 1000; n++ {
		cand := cleanBaseName
		if n > 1 {
			cand = fmt.Sprintf("%s (%d)", cleanBaseName, n)
		}
		candPath := filepath.Join(dir, cand)
		mkErr := os.Mkdir(candPath, 0o755)
		if mkErr == nil {
			chosenName = cand
			chosenPath = candPath
			break
		}
		if errors.Is(mkErr, os.ErrExist) {
			continue
		}
		return nil, connect.NewError(connect.CodePermissionDenied, mkErr)
	}
	if chosenPath == "" {
		return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("too many colliding folder names"))
	}

	entry := &mfv1.FsEntry{
		Name:           chosenName,
		Path:           chosenPath,
		Kind:           mfv1.FsEntryKind_FS_ENTRY_KIND_FOLDER,
		ModifiedUnixMs: time.Now().UnixMilli(),
		TypeLabel:      "文件夹",
		NodeId:         h.effectiveNodeID(),
	}
	if cmdID != "" {
		h.dedupMu.Lock()
		h.dedupCreate.put(cmdID, entry)
		h.dedupMu.Unlock()
	}
	return connect.NewResponse(&mfv1.CreateDirectoryResponse{Entry: entry}), nil
}

func (h *Handler) RenameEntry(_ context.Context, req *connect.Request[mfv1.RenameEntryRequest]) (*connect.Response[mfv1.RenameEntryResponse], error) {
	cmdID := ""
	if req.Msg.Meta != nil {
		cmdID = req.Msg.Meta.CommandId
	}
	if cmdID != "" {
		h.dedupMu.Lock()
		if prev, ok := h.dedupRename.get(cmdID); ok {
			h.dedupMu.Unlock()
			return connect.NewResponse(prev), nil
		}
		h.dedupMu.Unlock()
	}

	cleanNew, err := ValidateLeafName(req.Msg.NewName)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}

	oldPath := cleanPath(req.Msg.Path)
	st, err := os.Lstat(oldPath)
	if err != nil {
		return nil, connect.NewError(connect.CodeNotFound, err)
	}

	parentDir := filepath.Dir(oldPath)
	nextPath := filepath.Join(parentDir, cleanNew)
	// Changing only the case of a name finds the entry itself on a case-insensitive disk. On a case-sensitive one it can
	// find another file, which os.Rename would silently replace.
	if taken, existErr := os.Lstat(nextPath); existErr == nil && !os.SameFile(st, taken) {
		return connect.NewResponse(&mfv1.RenameEntryResponse{Conflict: true}), nil
	}

	if err := os.Rename(oldPath, nextPath); err != nil {
		return nil, connect.NewError(connect.CodePermissionDenied, err)
	}

	kind := mfv1.FsEntryKind_FS_ENTRY_KIND_FILE
	typeLabel := classifyFileTypeLabel(cleanNew)
	var size uint64
	if st.IsDir() {
		kind = mfv1.FsEntryKind_FS_ENTRY_KIND_FOLDER
		typeLabel = "文件夹"
	} else {
		size = uint64(st.Size())
	}

	resp := &mfv1.RenameEntryResponse{
		Conflict: false,
		Entry: &mfv1.FsEntry{
			Name:           cleanNew,
			Path:           nextPath,
			Kind:           kind,
			ModifiedUnixMs: time.Now().UnixMilli(),
			ByteSize:       size,
			TypeLabel:      typeLabel,
			NodeId:         h.effectiveNodeID(),
		},
	}
	if cmdID != "" {
		h.dedupMu.Lock()
		h.dedupRename.put(cmdID, resp)
		h.dedupMu.Unlock()
	}
	return connect.NewResponse(resp), nil
}
