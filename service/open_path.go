package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"connectrpc.com/connect"

	mfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1"
	"vantaloom.dev/sdk/go/proc"
)

// OpenPath opens a file with this machine's default program (L68: an artifact the workbench cannot render). The opener
// is started detached and without a console window (sdk/go/proc), so it outlives the plugin and never flashes a window.
func (h *Handler) OpenPath(_ context.Context, req *connect.Request[mfv1.OpenPathRequest]) (*connect.Response[mfv1.OpenPathResponse], error) {
	p := strings.TrimSpace(req.Msg.GetPath())
	if p == "" || !filepath.IsAbs(p) {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("machine-files: an absolute path is required, got %q", p))
	}
	if _, err := os.Stat(p); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("machine-files: %s does not exist", p))
		}
		return nil, connect.NewError(connectCodeFromDirErr(err), err)
	}
	bin, args, err := systemOpener(p)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnimplemented, err)
	}
	if _, err := proc.StartDetached(proc.Spec{Path: bin, Args: args}); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("machine-files: open %s: %w", p, err))
	}
	return connect.NewResponse(&mfv1.OpenPathResponse{}), nil
}
