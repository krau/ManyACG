package vision

import (
	"image"
	"image/color"
	"image/draw"
	"math"

	xdraw "golang.org/x/image/draw"
)

const inv255 = float32(1.0 / 255.0)

var letterboxPadUniform = image.NewUniform(color.RGBA{R: 114, G: 114, B: 114, A: 255})

type letterboxTransform struct {
	Scale        float64
	PadX         int
	PadY         int
	InputSize    int
	NewWidth     int
	NewHeight    int
	SourceWidth  int
	SourceHeight int
}

// newLetterboxTransform mirrors Ultralytics' letterbox geometry: the image keeps
// its aspect ratio, is resized to the longest side and padded with 114.
func newLetterboxTransform(width, height, size int) letterboxTransform {
	transform := letterboxTransform{
		InputSize:    size,
		SourceWidth:  width,
		SourceHeight: height,
	}
	if width <= 0 || height <= 0 || size <= 0 {
		return transform
	}
	transform.Scale = math.Min(float64(size)/float64(width), float64(size)/float64(height))
	transform.NewWidth = max(1, int(math.Round(float64(width)*transform.Scale)))
	transform.NewHeight = max(1, int(math.Round(float64(height)*transform.Scale)))
	transform.PadX = int(math.Round(float64(size-transform.NewWidth)/2 - 0.1))
	transform.PadY = int(math.Round(float64(size-transform.NewHeight)/2 - 0.1))
	return transform
}

// mapRect converts a rectangle in letterboxed input coordinates back to source
// image pixels.
func (t letterboxTransform) mapRect(rect Rect) Rect {
	if t.Scale <= 0 {
		return Rect{}
	}
	return Rect{
		X1: (rect.X1 - float64(t.PadX)) / t.Scale,
		Y1: (rect.Y1 - float64(t.PadY)) / t.Scale,
		X2: (rect.X2 - float64(t.PadX)) / t.Scale,
		Y2: (rect.Y2 - float64(t.PadY)) / t.Scale,
	}
}

// fillLetterboxNCHW letterboxes img onto the reusable size x size RGBA canvas
// with 114-gray padding (compositing alpha via Over) using xdraw.ApproxBiLinear,
// then converts the canvas into NCHW float32 [0,1] in dst.
func fillLetterboxNCHW(img image.Image, size int, canvas *image.RGBA, dst []float32) letterboxTransform {
	bounds := img.Bounds()
	transform := newLetterboxTransform(bounds.Dx(), bounds.Dy(), size)
	if canvas == nil || canvas.Bounds().Dx() != size || canvas.Bounds().Dy() != size {
		canvas = image.NewRGBA(image.Rect(0, 0, size, size))
	}
	draw.Draw(canvas, canvas.Bounds(), letterboxPadUniform, image.Point{}, draw.Src)
	if transform.Scale > 0 && transform.NewWidth > 0 && transform.NewHeight > 0 {
		dstRect := image.Rect(
			transform.PadX,
			transform.PadY,
			transform.PadX+transform.NewWidth,
			transform.PadY+transform.NewHeight,
		)
		xdraw.ApproxBiLinear.Scale(canvas, dstRect, img, bounds, xdraw.Over, nil)
	}
	rgbaToNCHW01Into(canvas, dst)
	return transform
}

func rgbaToNCHW01Into(img *image.RGBA, dst []float32) {
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	plane := width * height
	pix := img.Pix
	for y := range height {
		row := y * img.Stride
		dstRow := y * width
		for x := range width {
			offset := row + x*4
			index := dstRow + x
			dst[index] = float32(pix[offset]) * inv255
			dst[plane+index] = float32(pix[offset+1]) * inv255
			dst[2*plane+index] = float32(pix[offset+2]) * inv255
		}
	}
}

func clipRect(rect Rect, width, height float64) Rect {
	rect.X1 = math.Max(0, math.Min(rect.X1, width))
	rect.X2 = math.Max(0, math.Min(rect.X2, width))
	rect.Y1 = math.Max(0, math.Min(rect.Y1, height))
	rect.Y2 = math.Max(0, math.Min(rect.Y2, height))
	if rect.X2 < rect.X1 {
		rect.X1, rect.X2 = rect.X2, rect.X1
	}
	if rect.Y2 < rect.Y1 {
		rect.Y1, rect.Y2 = rect.Y2, rect.Y1
	}
	return rect
}

func normalizeRect(rect Rect, width, height int) Rect {
	if width <= 0 || height <= 0 {
		return Rect{}
	}
	rect = clipRect(rect, float64(width), float64(height))
	return Rect{
		X1: rect.X1 / float64(width),
		Y1: rect.Y1 / float64(height),
		X2: rect.X2 / float64(width),
		Y2: rect.Y2 / float64(height),
	}
}

func validRect(rect Rect) bool {
	return rect.X2 > rect.X1 && rect.Y2 > rect.Y1
}

func rectArea(rect Rect) float64 {
	return math.Max(0, rect.X2-rect.X1) * math.Max(0, rect.Y2-rect.Y1)
}

func intersectionArea(a, b Rect) float64 {
	return rectArea(Rect{
		X1: math.Max(a.X1, b.X1),
		Y1: math.Max(a.Y1, b.Y1),
		X2: math.Min(a.X2, b.X2),
		Y2: math.Min(a.Y2, b.Y2),
	})
}
