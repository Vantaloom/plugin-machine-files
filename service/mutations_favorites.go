package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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

type persistedFavoritePlace struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Path  string `json:"path"`
	Icon  string `json:"icon,omitempty"`
}

type persistedFavoritesState struct {
	Places []persistedFavoritePlace `json:"places"`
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
	dir := strings.TrimSpace(req.Msg.DirPath)
	if dir == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("cannot mkdir at virtual drive root"))
	}
	if len(dir) == 2 && dir[1] == ':' {
		dir += `\`
	}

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

	oldPath := filepath.Clean(strings.TrimSpace(req.Msg.Path))
	st, err := os.Lstat(oldPath)
	if err != nil {
		return nil, connect.NewError(connect.CodeNotFound, err)
	}

	parentDir := filepath.Dir(oldPath)
	nextPath := filepath.Join(parentDir, cleanNew)
	if !strings.EqualFold(oldPath, nextPath) {
		if _, existErr := os.Lstat(nextPath); existErr == nil {
			resp := &mfv1.RenameEntryResponse{Conflict: true}
			return connect.NewResponse(resp), nil
		}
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

func (h *Handler) getFavoritePlaces() []persistedFavoritePlace {
	if h.favStore != nil {
		st, _ := h.favStore.Get()
		return slices.Clone(st.Places)
	}
	h.memFavMu.RLock()
	defer h.memFavMu.RUnlock()
	return slices.Clone(h.memFavs)
}

func (h *Handler) mutateFavoritePlaces(fn func([]persistedFavoritePlace) []persistedFavoritePlace) error {
	if h.favStoreErr != nil {
		return h.favStoreErr
	}
	if h.favStore != nil {
		_, _, err := h.favStore.Update(0, func(cur persistedFavoritesState) (persistedFavoritesState, error) {
			return persistedFavoritesState{Places: fn(slices.Clone(cur.Places))}, nil
		})
		return err
	}
	h.memFavMu.Lock()
	h.memFavs = fn(slices.Clone(h.memFavs))
	h.memFavMu.Unlock()
	return nil
}

func (h *Handler) UpsertFavoritePlace(ctx context.Context, req *connect.Request[mfv1.UpsertFavoritePlaceRequest]) (*connect.Response[mfv1.UpsertFavoritePlaceResponse], error) {
	in := req.Msg.GetPlace()
	if in == nil || strings.TrimSpace(in.GetPath()) == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("place.path is required"))
	}
	cleanPath := filepath.Clean(strings.TrimSpace(in.GetPath()))
	id := strings.TrimSpace(in.GetId())
	if id == "" {
		id = "fav-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	label := strings.TrimSpace(in.GetLabel())
	if label == "" {
		label = filepath.Base(cleanPath)
	}
	icon := strings.TrimSpace(in.GetIcon())
	if icon == "" {
		icon = "folder"
	}
	entry := persistedFavoritePlace{ID: id, Label: label, Path: cleanPath, Icon: icon}
	if err := h.mutateFavoritePlaces(func(cur []persistedFavoritePlace) []persistedFavoritePlace {
		idx := slices.IndexFunc(cur, func(p persistedFavoritePlace) bool {
			return p.ID == id || strings.EqualFold(p.Path, cleanPath)
		})
		if idx >= 0 {
			cur[idx] = entry
			return cur
		}
		return append(cur, entry)
	}); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	metaRes, err := h.GetMachineMeta(ctx, connect.NewRequest(&mfv1.GetMachineMetaRequest{}))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&mfv1.UpsertFavoritePlaceResponse{Places: metaRes.Msg.GetPlaces()}), nil
}

func (h *Handler) DeleteFavoritePlace(ctx context.Context, req *connect.Request[mfv1.DeleteFavoritePlaceRequest]) (*connect.Response[mfv1.DeleteFavoritePlaceResponse], error) {
	pid := strings.TrimSpace(req.Msg.GetPlaceId())
	if pid == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("place_id is required"))
	}
	if err := h.mutateFavoritePlaces(func(cur []persistedFavoritePlace) []persistedFavoritePlace {
		return slices.DeleteFunc(cur, func(p persistedFavoritePlace) bool { return p.ID == pid })
	}); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	metaRes, err := h.GetMachineMeta(ctx, connect.NewRequest(&mfv1.GetMachineMetaRequest{}))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&mfv1.DeleteFavoritePlaceResponse{Places: metaRes.Msg.GetPlaces()}), nil
}
