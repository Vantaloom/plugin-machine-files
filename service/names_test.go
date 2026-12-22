package service_test

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"vantaloom.dev/plugins/machine-files/service"
	mfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1"
)

// 文件名不是合法 Unicode 时，只有这一项显示替代字符，整个目录仍能列出。
func TestNameThatIsNotUnicode(t *testing.T) {
	dir := t.TempDir()
	name := "bad-\xff.txt"
	if runtime.GOOS == "windows" {
		name = "bad-\xed\xa0\x80.txt" // an unpaired surrogate, the way Go spells it
	}
	if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
		t.Skipf("this disk refuses such names: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "good.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := service.NewHandler().ListDirectory(context.Background(), connect.NewRequest(&mfv1.ListDirectoryRequest{Path: dir}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := proto.Marshal(res.Msg); err != nil {
		t.Fatalf("the listing cannot be sent: %v", err)
	}
	names := map[string]bool{}
	for _, e := range res.Msg.Entries {
		names[e.Name] = true
	}
	if len(names) != 2 || !names["bad-\uFFFD.txt"] || !names["good.txt"] {
		t.Fatalf("names: %+q", slices.Collect(maps.Keys(names)))
	}
}

// 只改大小写可以改名；区分大小写的磁盘上，已有的同名异写文件不能被覆盖。
func TestRenameThatOnlyChangesCase(t *testing.T) {
	dir := t.TempDir()
	upper, lower := filepath.Join(dir, "Note.txt"), filepath.Join(dir, "note.txt")
	if err := os.WriteFile(upper, []byte("upper"), 0o644); err != nil {
		t.Fatal(err)
	}
	rename := func() *mfv1.RenameEntryResponse {
		res, err := service.NewHandler().RenameEntry(context.Background(), connect.NewRequest(&mfv1.RenameEntryRequest{Path: upper, NewName: "note.txt"}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg
	}
	if _, err := os.Stat(lower); err != nil { // case-sensitive disk
		if err := os.WriteFile(lower, []byte("lower"), 0o644); err != nil {
			t.Fatal(err)
		}
		if !rename().Conflict {
			t.Fatal("overwrote another file")
		}
		if raw, _ := os.ReadFile(lower); string(raw) != "lower" {
			t.Fatalf("the other file now holds %q", raw)
		}
		return
	}
	if rename().Conflict {
		t.Fatal("the entry conflicts with itself")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "note.txt" {
		t.Fatalf("entries: %v", entries)
	}
}
