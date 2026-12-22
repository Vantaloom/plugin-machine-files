package service

import (
	"encoding/binary"
	"path/filepath"
	"strings"

	commonv1 "vantaloom.dev/proto/gen/vantaloom/common/v1"
	"vantaloom.dev/sdk/go/arena"
	"vantaloom.dev/sdk/go/fsutil"
)

// imageMime is fsutil.ImageMime plus AVIF, which the workbench's browser shows as well.
func imageMime(path string) (string, bool) {
	if strings.EqualFold(filepath.Ext(path), ".avif") {
		return "image/avif", true
	}
	return fsutil.ImageMime(path)
}

// imageDimensions reads the pixel size and the actual format from the file header; nil when the header does not say.
func imageDimensions(data []byte) *commonv1.ImageDimensions {
	if meta, ok := arena.SniffImageDimensions(data); ok {
		return &commonv1.ImageDimensions{Width: meta.Width, Height: meta.Height, Format: meta.Format}
	}
	return bmpDimensions(data)
}

func bmpDimensions(data []byte) *commonv1.ImageDimensions {
	// Headers older than the 40-byte BITMAPINFOHEADER store the size as 16-bit numbers.
	if len(data) < 26 || string(data[:2]) != "BM" || binary.LittleEndian.Uint32(data[14:18]) < 40 {
		return nil
	}
	size := func(b []byte) uint32 { // negative height: rows run top to bottom
		v := int64(int32(binary.LittleEndian.Uint32(b)))
		return uint32(max(v, -v))
	}
	w, h := size(data[18:22]), size(data[22:26])
	if w == 0 || h == 0 {
		return nil
	}
	return &commonv1.ImageDimensions{Width: w, Height: h, Format: "bmp"}
}
