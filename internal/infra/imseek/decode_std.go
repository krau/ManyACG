//go:build !vips

package imseek

import "image"

func decodeImageFallback(_ []byte, _ int, origErr error) (image.Image, error) {
	return nil, origErr
}
