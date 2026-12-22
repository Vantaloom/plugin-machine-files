package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	mfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1"
	"vantaloom.dev/sdk/go/proc"
)

func list(t *testing.T, path string) *mfv1.ListDirectoryResponse {
	t.Helper()
	res, err := NewHandler().ListDirectory(context.Background(), connect.NewRequest(&mfv1.ListDirectoryRequest{Path: path}))
	if err != nil {
		t.Fatalf("list %q: %v", path, err)
	}
	return res.Msg
}

func entryNamed(t *testing.T, res *mfv1.ListDirectoryResponse, name string) *mfv1.FsEntry {
	t.Helper()
	for _, e := range res.Entries {
		if strings.EqualFold(e.Name, name) {
			return e
		}
	}
	t.Fatalf("no entry %q in %v", name, res.Entries)
	return nil
}

// `C:` 是盘符根目录，不是本进程在该盘上的当前目录。
func TestBareDriveListsItsRoot(t *testing.T) {
	drive := filepath.VolumeName(os.Getenv("SystemRoot"))
	windows := filepath.Base(os.Getenv("SystemRoot"))
	for _, input := range []string{drive, " " + drive + " ", drive + `\`, drive + "/"} {
		if e := entryNamed(t, list(t, input), windows); e.Path != drive+`\`+e.Name {
			t.Fatalf("%q: path %q", input, e.Path)
		}
	}
}

// 目录联接要能当文件夹点进去。
func TestJunctionIsAFolder(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "inside.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	mk, err := proc.Start(context.Background(), proc.Spec{Path: "cmd", Args: []string{"/c", "mklink", "/J", link, target}})
	if err != nil {
		t.Fatal(err)
	}
	if err := mk.Wait(); err != nil {
		t.Fatalf("mklink /J: %v", err)
	}
	if e := entryNamed(t, list(t, dir), "link"); e.Kind != mfv1.FsEntryKind_FS_ENTRY_KIND_FOLDER || e.TypeLabel != "文件夹" {
		t.Fatalf("junction reported as %v", e)
	}
	entryNamed(t, list(t, link), "inside.txt")
}

func TestPathsAreNormalized(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "a.txt")
	for _, input := range []string{dir, dir + `\`, filepath.ToSlash(dir), dir + `\..\` + filepath.Base(dir)} {
		if e := entryNamed(t, list(t, input), "a.txt"); e.Path != want {
			t.Fatalf("%q: path %q, want %q", input, e.Path, want)
		}
	}
	for _, e := range list(t, "/").Entries {
		if e.Path != `\`+e.Name {
			t.Fatalf("/: path %q", e.Path)
		}
	}
}

func TestUnreachableShareIsAnError(t *testing.T) {
	res, err := NewHandler().ListDirectory(context.Background(), connect.NewRequest(&mfv1.ListDirectoryRequest{Path: `\\127.0.0.1\vtl-no-such-share$`}))
	if err == nil {
		t.Fatalf("want an error, got %v", res.Msg)
	}
}

func TestLongPaths(t *testing.T) {
	long := strings.Repeat("n", 250)
	for dir, want := range map[string]string{
		`C:\`:                    `C:\*`,
		`C:\a`:                   `C:\a\*`,
		`\\server\share`:         `\\server\share\*`,
		`C:\` + long:             `\\?\C:\` + long + `\*`,
		`\\server\share\` + long: `\\?\UNC\server\share\` + long + `\*`,
		`\\?\C:\` + long:         `\\?\C:\` + long + `\*`,
	} {
		if got := searchPattern(dir); got != want {
			t.Errorf("searchPattern(%q) = %q, want %q", dir, got, want)
		}
	}
	deep := filepath.Join(t.TempDir(), strings.Repeat("a", 120), strings.Repeat("b", 120), strings.Repeat("c", 120))
	if err := os.MkdirAll(filepath.Join(deep, "leaf"), 0o755); err != nil {
		t.Fatal(err)
	}
	if e := entryNamed(t, list(t, deep), "leaf"); e.Path != filepath.Join(deep, "leaf") {
		t.Fatalf("path %q", e.Path)
	}
}
