//go:build vips

package imseek

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"sync"

	vips "github.com/cshum/vipsgen/v2/vips816"
)

var vipsInitOnce sync.Once

// decodeImageFallback uses libvips streaming thumbnailing to safely decode
// oversized images (>50M pixels) and formats Go's stdlib doesn't support (e.g. AVIF)
// without loading the full uncompressed pixel buffer into Go memory.
func decodeImageFallback(imageBytes []byte, maxEdge int, origErr error) (image.Image, error) {
	vipsInitOnce.Do(func() {
		vips.Startup(nil)
	})
	if maxEdge <= 0 {
		maxEdge = 1024
	}
	opts := vips.DefaultThumbnailBufferOptions()
	opts.Height = maxEdge
	opts.Size = vips.SizeDown

	vimg, err := vips.NewThumbnailBuffer(imageBytes, maxEdge, opts)
	if err != nil {
		return nil, fmt.Errorf("%w (vips fallback failed: %v)", origErr, err)
	}
	defer vimg.Close()

	pngOpts := vips.DefaultPngsaveBufferOptions()
	comp := 1
	pngOpts.Compression = &comp
	buf, err := vimg.PngsaveBuffer(pngOpts)
	if err != nil {
		return nil, fmt.Errorf("%w (vips png encode failed: %v)", origErr, err)
	}
	img, err := png.Decode(bytes.NewReader(buf))
	if err != nil {
		return nil, fmt.Errorf("%w (vips png decode failed: %v)", origErr, err)
	}
	return img, nil
}
