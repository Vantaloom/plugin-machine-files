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
