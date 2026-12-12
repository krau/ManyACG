package vision

import (
	"image"
	"image/color"
	"image/draw"
	"math"

	xdraw "golang.org/x/image/draw"
)

func resizeRGBA(src image.Image, width, height int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}

func resizeBilinear(src image.Image, width, height int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}

func flattenOnWhite(src image.Image) *image.RGBA {
	bounds := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), src, bounds.Min, draw.Over)
	return dst
}

func rgbaToNCHW(img *image.RGBA, mean, std [3]float64) []float32 {
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	plane := width * height
	data := make([]float32, 3*plane)
	for y := 0; y < height; y++ {
		row := y * img.Stride
		for x := 0; x < width; x++ {
			offset := row + x*4
			index := y*width + x
			data[index] = float32((float64(img.Pix[offset]) - mean[0]) / std[0])
			data[plane+index] = float32((float64(img.Pix[offset+1]) - mean[1]) / std[1])
			data[2*plane+index] = float32((float64(img.Pix[offset+2]) - mean[2]) / std[2])
		}
	}
	return data
}

func rgbaToNCHW01(img *image.RGBA) []float32 {
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	plane := width * height
	data := make([]float32, 3*plane)
	for y := 0; y < height; y++ {
		row := y * img.Stride
		for x := 0; x < width; x++ {
			offset := row + x*4
			index := y*width + x
			data[index] = float32(img.Pix[offset]) / 255
			data[plane+index] = float32(img.Pix[offset+1]) / 255
			data[2*plane+index] = float32(img.Pix[offset+2]) / 255
		}
	}
	return data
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

func denormalizeRect(rect Rect, width, height int) Rect {
	return Rect{
		X1: rect.X1 * float64(width),
		Y1: rect.Y1 * float64(height),
		X2: rect.X2 * float64(width),
		Y2: rect.Y2 * float64(height),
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

func iou(a, b Rect) float64 {
	inter := intersectionArea(a, b)
	if inter <= 0 {
		return 0
	}
	union := rectArea(a) + rectArea(b) - inter
	if union <= 0 {
		return 0
	}
	return inter / union
}
