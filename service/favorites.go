package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	mfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1"
	"vantaloom.dev/sdk/go/config"
)

type favoritePlace struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Path  string `json:"path"`
	Icon  string `json:"icon,omitempty"`
}

// favoritesFile is what version 3.1.0 wrote and what is still written, so that going back to it keeps the favorites.
type favoritesFile struct {
	Places []favoritePlace `json:"places"`
}

// favoritesStore keeps the user's favorite places, in memory only when path is empty.
type favoritesStore struct {
	path    string
	loadErr error // the file exists but cannot be read: changes are refused rather than overwriting it

	mu     sync.Mutex
	places []favoritePlace
}

func loadFavorites(path string) *favoritesStore {
	s := &favoritesStore{path: path}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s
	}
	// Versions up to 3.0.x wrapped the same list in `data`.
	var file struct {
		favoritesFile
		Data favoritesFile `json:"data"`
	}
	if err == nil {
		err = json.Unmarshal(raw, &file)
	}
	if err != nil {
		s.loadErr = fmt.Errorf("machine-files: read favorites %s: %w", path, err)
		fmt.Fprintln(os.Stderr, s.loadErr)
		return s
	}
	s.places = file.Places
	if s.places == nil {
		s.places = file.Data.Places
	}
	return s
}

func (s *favoritesStore) list() []favoritePlace {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.places)
}

// update applies fn to a copy of the list and keeps the result once it is on disk.
func (s *favoritesStore) update(fn func([]favoritePlace) []favoritePlace) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadErr != nil {
		return s.loadErr
	}
	next := fn(slices.Clone(s.places))
	if s.path != "" {
		// `places` is always a list: null would be taken for the older format when the file is read back.
		raw, err := json.MarshalIndent(favoritesFile{Places: append([]favoritePlace{}, next...)}, "", "  ")
		if err != nil {
			return err
		}
		if err := config.WriteFileAtomic(s.path, append(raw, '\n'), 0o600); err != nil {
			return fmt.Errorf("machine-files: write favorites: %w", err)
		}
	}
	s.places = next
	return nil
}

func (h *Handler) UpsertFavoritePlace(ctx context.Context, req *connect.Request[mfv1.UpsertFavoritePlaceRequest]) (*connect.Response[mfv1.UpsertFavoritePlaceResponse], error) {
	in := req.Msg.GetPlace()
	if strings.TrimSpace(in.GetPath()) == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("place.path is required"))
	}
	path := cleanPath(in.GetPath())
	id := strings.TrimSpace(in.GetId())
	if id == "" {
		id = "fav-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	label := strings.TrimSpace(in.GetLabel())
	if label == "" {
		label = filepath.Base(path)
		if label == string(filepath.Separator) {
			label = path // a drive root has no name of its own
		}
	}
	icon := strings.TrimSpace(in.GetIcon())
	if icon == "" {
		icon = "folder"
	}
	entry := favoritePlace{ID: id, Label: label, Path: path, Icon: icon}
	if err := h.favorites.update(func(cur []favoritePlace) []favoritePlace {
		idx := slices.IndexFunc(cur, func(p favoritePlace) bool {
			return p.ID == id || strings.EqualFold(p.Path, path)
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
	if err := h.favorites.update(func(cur []favoritePlace) []favoritePlace {
		return slices.DeleteFunc(cur, func(p favoritePlace) bool { return p.ID == pid })
	}); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	metaRes, err := h.GetMachineMeta(ctx, connect.NewRequest(&mfv1.GetMachineMetaRequest{}))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&mfv1.DeleteFavoritePlaceResponse{Places: metaRes.Msg.GetPlaces()}), nil
}
