package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"connectrpc.com/connect"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	mfv1 "vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1"
	"vantaloom.dev/sdk/go/arena"
	"vantaloom.dev/sdk/go/fsutil"
)

// ReadFile reads one file on this machine to look at it (read-only): a file outside every workspace — an image an
// agent read, a screenshot in a temp folder — opened in a file tab (H4). Text comes with `\n` line breaks, an image
// as a data URL with its size; past the inline bound only the size is given.
func (h *Handler) ReadFile(_ context.Context, req *connect.Request[mfv1.ReadFileRequest]) (*connect.Response[mfv1.ReadFileResponse], error) {
	p := strings.TrimSpace(req.Msg.GetPath())
	if p == "" || !filepath.IsAbs(p) {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("machine-files: an absolute path is required, got %q", p))
	}
	st, err := os.Stat(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return connect.NewResponse(&mfv1.ReadFileResponse{Exists: false}), nil
		}
		return nil, connect.NewError(connectCodeFromDirErr(err), err)
	}
	if st.IsDir() {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("machine-files: %s is a folder", p))
	}
	size := uint64(st.Size())
	if size > fsutil.MaxInlineFileBytes {
		return connect.NewResponse(&mfv1.ReadFileResponse{Exists: true, Kind: mfv1.MachineFileKind_MACHINE_FILE_KIND_BINARY, ByteSize: size, TooLarge: true}), nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, connect.NewError(connectCodeFromDirErr(err), err)
	}
	if mime, ok := fsutil.ImageMime(p); ok {
		out := &mfv1.ReadFileResponse{
			Exists: true, Kind: mfv1.MachineFileKind_MACHINE_FILE_KIND_IMAGE, ByteSize: size, Mime: mime,
			DataUrl: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data),
		}
		if meta, ok := arena.SniffImageDimensions(data); ok {
			out.ImageDimensions = &commonv1.ImageDimensions{Width: meta.Width, Height: meta.Height}
		}
		if strings.EqualFold(filepath.Ext(p), ".svg") && !fsutil.LikelyBinary(data) {
			out.Text = fsutil.NormalizeLF(string(data))
		}
		return connect.NewResponse(out), nil
	}
	if fsutil.LikelyBinary(data) {
		return connect.NewResponse(&mfv1.ReadFileResponse{Exists: true, Kind: mfv1.MachineFileKind_MACHINE_FILE_KIND_BINARY, ByteSize: size}), nil
	}
	return connect.NewResponse(&mfv1.ReadFileResponse{
		Exists: true, Kind: mfv1.MachineFileKind_MACHINE_FILE_KIND_TEXT, ByteSize: size, Mime: "text/plain; charset=utf-8",
		Text: fsutil.NormalizeLF(string(data)),
	}), nil
}
