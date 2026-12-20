package service_test

import (
	"context"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	"vantaloom.dev/plugins/machine-files/service"
	mfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1"
)

// Opening with the system program refuses relative paths and reports a missing file as NOT_FOUND (nothing is started).
func TestOpenPathRefusals(t *testing.T) {
	h := service.NewHandler()
	ctx := context.Background()
	_, err := h.OpenPath(ctx, connect.NewRequest(&mfv1.OpenPathRequest{Path: "relative/a.txt"}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("relative path: want InvalidArgument, got %v", err)
	}
	_, err = h.OpenPath(ctx, connect.NewRequest(&mfv1.OpenPathRequest{Path: filepath.Join(t.TempDir(), "gone.pdf")}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("missing file: want NotFound, got %v", err)
	}
}
