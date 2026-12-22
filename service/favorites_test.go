package service_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"connectrpc.com/connect"

	"vantaloom.dev/plugins/machine-files/service"
	mfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1"
)

func favoritesIn(t *testing.T, h *service.Handler) map[string]*mfv1.FsPlace {
	t.Helper()
	res, err := h.GetMachineMeta(context.Background(), connect.NewRequest(&mfv1.GetMachineMetaRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*mfv1.FsPlace{}
	for _, p := range res.Msg.Places {
		out[p.Id] = p
	}
	return out
}

func upsert(h *service.Handler, place *mfv1.FsPlace) error {
	_, err := h.UpsertFavoritePlace(context.Background(), connect.NewRequest(&mfv1.UpsertFavoritePlaceRequest{Place: place}))
	return err
}

// 3.0.x（Go）和 3.1.0（Rust）写的收藏都要读得到，写回后 3.1.0 仍能读取。
func TestFavoritesOfEarlierVersionsSurvive(t *testing.T) {
	for version, content := range map[string]string{
		"3.0.x": `{"revision":3,"updatedAtUnixMs":1,"data":{"places":[{"id":"old","label":"旧收藏","path":"/vtl/old","icon":"star"}]}}`,
		"3.1.0": `{"places":[{"id":"old","label":"旧收藏","path":"/vtl/old","icon":"star"}]}`,
	} {
		t.Run(version, func(t *testing.T) {
			dataDir := t.TempDir()
			file := filepath.Join(dataDir, "config", "machine-favorites.json")
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			h := service.NewHandlerWithDataDir(dataDir)
			if p := favoritesIn(t, h)["old"]; p.GetLabel() != "旧收藏" || p.GetIcon() != "star" {
				t.Fatalf("favorite lost: %v", p)
			}
			if err := upsert(h, &mfv1.FsPlace{Id: "new", Path: "/vtl/new"}); err != nil {
				t.Fatal(err)
			}
			var asRust struct {
				Places []struct{ ID, Label, Path string }
			}
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &asRust); err != nil || len(asRust.Places) != 2 || asRust.Places[0].ID != "old" || asRust.Places[1].Label != "new" {
				t.Fatalf("3.1.0 would read %+v (%v)", asRust, err)
			}
			again := favoritesIn(t, service.NewHandlerWithDataDir(dataDir))
			if again["old"] == nil || again["new"] == nil {
				t.Fatalf("after restart: %v", again)
			}
		})
	}
}

// 全部删光后重启仍是空的，不会退回旧格式里的内容。
func TestDeletedFavoritesStayDeleted(t *testing.T) {
	dataDir := t.TempDir()
	h := service.NewHandlerWithDataDir(dataDir)
	if err := upsert(h, &mfv1.FsPlace{Id: "x", Path: "/vtl/x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.DeleteFavoritePlace(context.Background(), connect.NewRequest(&mfv1.DeleteFavoritePlaceRequest{PlaceId: "x"})); err != nil {
		t.Fatal(err)
	}
	if p := favoritesIn(t, service.NewHandlerWithDataDir(dataDir))["x"]; p != nil {
		t.Fatalf("came back: %v", p)
	}
	raw, _ := os.ReadFile(filepath.Join(dataDir, "config", "machine-favorites.json"))
	if string(raw) != "{\n  \"places\": []\n}\n" {
		t.Fatalf("file: %s", raw)
	}
}

func TestUnreadableFavoritesAreNotOverwritten(t *testing.T) {
	dataDir := t.TempDir()
	file := filepath.Join(dataDir, "config", "machine-favorites.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"places":[{`), 0o644); err != nil {
		t.Fatal(err)
	}
	h := service.NewHandlerWithDataDir(dataDir)
	if err := upsert(h, &mfv1.FsPlace{Path: "/vtl/x"}); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("want Internal, got %v", err)
	}
	if raw, _ := os.ReadFile(file); string(raw) != `{"places":[{` {
		t.Fatalf("file was changed: %s", raw)
	}
	favoritesIn(t, h) // 其余位置照常可用
}

func TestDriveAsFavorite(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("drives exist on Windows only")
	}
	h := service.NewHandler()
	if err := upsert(h, &mfv1.FsPlace{Id: "c", Path: "C:"}); err != nil {
		t.Fatal(err)
	}
	if p := favoritesIn(t, h)["c"]; p.GetPath() != `C:\` || p.GetLabel() != `C:\` {
		t.Fatalf("got %v", p)
	}
}
