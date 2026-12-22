package service_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"vantaloom.dev/plugins/machine-files/service"
	mfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1"
)

// A file outside every workspace can be looked at (H4: an image an agent read): an image comes as a data URL with
// its size, text with `\n` line breaks, anything else as binary; a missing file says so; a relative path is refused.
func TestReadFileForLookingAtIt(t *testing.T) {
	h := service.NewHandler()
	ctx := context.Background()
	dir := t.TempDir()
	png := filepath.Join(dir, "shot.png")
	// A 1x1 PNG.
	raw := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\x0f\x00\x00\x01\x01\x00\x05\x18\xd8N\x00\x00\x00\x00IEND\xaeB`\x82")
	if err := os.WriteFile(png, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	txt := filepath.Join(dir, "notes.txt")
	_ = os.WriteFile(txt, []byte("a\r\nb\r\n"), 0o644)
	bin := filepath.Join(dir, "blob.dat")
	_ = os.WriteFile(bin, []byte{0, 1, 2, 3}, 0o644)

	read := func(p string) (*mfv1.ReadFileResponse, error) {
		res, err := h.ReadFile(ctx, connect.NewRequest(&mfv1.ReadFileRequest{Path: p}))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}
	if r, err := read(png); err != nil || r.GetKind() != mfv1.MachineFileKind_MACHINE_FILE_KIND_IMAGE || !strings.HasPrefix(r.GetDataUrl(), "data:image/png;base64,") ||
		r.GetImageDimensions().GetWidth() != 1 || r.GetByteSize() != uint64(len(raw)) {
		t.Fatalf("image: %+v %v", r, err)
	}
	if r, err := read(txt); err != nil || r.GetKind() != mfv1.MachineFileKind_MACHINE_FILE_KIND_TEXT || r.GetText() != "a\nb\n" {
		t.Fatalf("text: %+v %v", r, err)
	}
	if r, err := read(bin); err != nil || r.GetKind() != mfv1.MachineFileKind_MACHINE_FILE_KIND_BINARY || r.GetText() != "" {
		t.Fatalf("binary: %+v %v", r, err)
	}
	if r, err := read(filepath.Join(dir, "gone.png")); err != nil || r.GetExists() {
		t.Fatalf("missing: %+v %v", r, err)
	}
	if _, err := read("relative/path.png"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("relative path: %v", err)
	}
}

func le32(v int32) string {
	return string([]byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)})
}

// 图片信息带实际格式和像素尺寸。取值与 3.1.0 相同，另外认得 SVG。
func TestImageFormatAndSize(t *testing.T) {
	dir := t.TempDir()
	pad := strings.Repeat("\x00", 16)
	for name, c := range map[string]struct {
		data, mime, format string
		w, h               uint32
	}{
		"a.png":        {"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x01\x40\x00\x00\x00\xf0", "image/png", "png", 320, 240},
		"a.gif":        {"GIF89a\x05\x00\x06\x00", "image/gif", "gif", 5, 6},
		"a.jpg":        {"\xff\xd8\xff\xe0\x00\x04ab\xff\xc0\x00\x0b\x08\x00\x07\x00\x09\x01\x11\x00\x00", "image/jpeg", "jpeg", 9, 7},
		"vp8.webp":     {"RIFF\x00\x00\x00\x00WEBPVP8 \x00\x00\x00\x00\x00\x00\x00\x9d\x01\x2a\x03\x00\x04\x00", "image/webp", "webp", 3, 4},
		"vp8x.webp":    {"RIFF\x00\x00\x00\x00WEBPVP8X" + pad[:8] + "\x09\x00\x00\x07\x00\x00", "image/webp", "webp", 10, 8},
		"a.bmp":        {"BM" + pad[:12] + le32(40) + le32(12) + le32(-34), "image/bmp", "bmp", 12, 34},
		"a.svg":        {"<svg width='3' height='4'/>", "image/svg+xml", "svg", 3, 4},
		"misnamed.png": {"GIF89a\x05\x00\x06\x00", "image/png", "gif", 5, 6},
		"a.avif":       {"\x00\x00\x00\x20ftypavif", "image/avif", "", 0, 0},
		"old.bmp":      {"BM" + pad[:12] + le32(12) + pad[:8], "image/bmp", "", 0, 0},
	} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(c.data), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := service.NewHandler().ReadFile(context.Background(), connect.NewRequest(&mfv1.ReadFileRequest{Path: p}))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := res.Msg
		if got.Kind != mfv1.MachineFileKind_MACHINE_FILE_KIND_IMAGE || got.Mime != c.mime {
			t.Errorf("%s: %v %q", name, got.Kind, got.Mime)
		}
		if d := got.GetImageDimensions(); d.GetFormat() != c.format || d.GetWidth() != c.w || d.GetHeight() != c.h {
			t.Errorf("%s: %v, want %s %dx%d", name, d, c.format, c.w, c.h)
		}
	}
}

// GBK 文本按 UTF-8 显示会是乱码，按二进制处理。
func TestGbkIsNotShownAsText(t *testing.T) {
	p := filepath.Join(t.TempDir(), "gbk.txt")
	if err := os.WriteFile(p, []byte("\xc4\xe3\xba\xc3"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := service.NewHandler().ReadFile(context.Background(), connect.NewRequest(&mfv1.ReadFileRequest{Path: p}))
	if err != nil || res.Msg.Kind != mfv1.MachineFileKind_MACHINE_FILE_KIND_BINARY || res.Msg.Text != "" {
		t.Fatalf("%v %v", res, err)
	}
}
