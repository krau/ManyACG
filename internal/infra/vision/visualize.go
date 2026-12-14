package vision

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

const maxVisualizationEdge = 1600

var visualizationPalette = [16]color.RGBA{
	{59, 130, 246, 255}, // 0 person
	{99, 102, 241, 255}, // 1 halfbody
	{16, 185, 129, 255}, // 2 head
	{34, 197, 94, 255},  // 3 face
	{6, 182, 212, 255},  // 4 eye
	{234, 179, 8, 255},  // 5 shoulder
	{249, 115, 22, 255}, // 6 armpit
	{236, 72, 153, 255}, // 7 bust
	{244, 63, 94, 255},  // 8 nipple
	{168, 85, 247, 255}, // 9 belly
	{20, 184, 166, 255}, // 10 hand
	{139, 92, 246, 255}, // 11 hip
	{217, 70, 239, 255}, // 12 buttocks
	{239, 68, 68, 255},  // 13 genitalia
	{185, 28, 28, 255},  // 14 anus
	{245, 158, 11, 255}, // 15 foot
}

// RenderVisualization draws color-coded bounding boxes and labels onto a copy
// of img (downscaled if larger than maxVisualizationEdge so labels stay clear).
func RenderVisualization(img image.Image, detections []Detection) *image.RGBA {
	bounds := img.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	dstW, dstH := srcW, srcH
	if maxEdge := max(srcW, srcH); maxEdge > maxVisualizationEdge {
		scale := float64(maxVisualizationEdge) / float64(maxEdge)
		dstW = max(1, int(math.Round(float64(srcW)*scale)))
		dstH = max(1, int(math.Round(float64(srcH)*scale)))
	}
	canvas := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	draw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, draw.Src)
	if dstW == srcW && dstH == srcH {
		draw.Draw(canvas, canvas.Bounds(), img, bounds.Min, draw.Over)
	} else {
		xdraw.ApproxBiLinear.Scale(canvas, canvas.Bounds(), img, bounds, xdraw.Over, nil)
	}

	thick := max(2, min(4, max(dstW, dstH)/400))
	for _, d := range detections {
		x1 := int(math.Round(d.BBox.X1 * float64(dstW)))
		y1 := int(math.Round(d.BBox.Y1 * float64(dstH)))
		x2 := int(math.Round(d.BBox.X2 * float64(dstW)))
		y2 := int(math.Round(d.BBox.Y2 * float64(dstH)))
		c := visualizationPalette[int(d.ClassID)%len(visualizationPalette)]
		drawBox(canvas, x1, y1, x2, y2, c, thick)
		tag := fmt.Sprintf("%s %.2f", d.Label, d.Confidence)
		if d.SubjectIndex >= 0 {
			tag = fmt.Sprintf("%s#%d %.2f", d.Label, d.SubjectIndex, d.Confidence)
		}
		drawTag(canvas, x1, y1, tag, c)
	}
	return canvas
}

// EncodeVisualizationJPEG renders detections onto img and encodes as JPEG.
func EncodeVisualizationJPEG(img image.Image, detections []Detection) ([]byte, error) {
	rendered := RenderVisualization(img, detections)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, rendered, &jpeg.Options{Quality: 92}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func drawBox(dst *image.RGBA, x1, y1, x2, y2 int, c color.RGBA, thick int) {
	b := dst.Bounds()
	x1 = max(b.Min.X, min(b.Max.X-1, x1))
	y1 = max(b.Min.Y, min(b.Max.Y-1, y1))
	x2 = max(b.Min.X, min(b.Max.X-1, x2))
	y2 = max(b.Min.Y, min(b.Max.Y-1, y2))
	for t := range thick {
		for x := x1; x <= x2; x++ {
			if y1+t < b.Max.Y {
				dst.SetRGBA(x, y1+t, c)
			}
			if y2-t >= b.Min.Y {
				dst.SetRGBA(x, y2-t, c)
			}
		}
		for y := y1; y <= y2; y++ {
			if x1+t < b.Max.X {
				dst.SetRGBA(x1+t, y, c)
			}
			if x2-t >= b.Min.X {
				dst.SetRGBA(x2-t, y, c)
			}
		}
	}
}

func drawTag(dst *image.RGBA, x, y int, text string, bg color.RGBA) {
	w := len(text)*7 + 6
	h := 15
	b := dst.Bounds()
	if y-h >= b.Min.Y {
		y -= h
	}
	if x+w > b.Max.X {
		x = max(b.Min.X, b.Max.X-w)
	}
	if y+h > b.Max.Y {
		y = max(b.Min.Y, b.Max.Y-h)
	}
	draw.Draw(dst, image.Rect(x, y, x+w, y+h), image.NewUniform(bg), image.Point{}, draw.Src)
	d := &font.Drawer{
		Dst:  dst,
		Src:  image.White,
		Face: basicfont.Face7x13,
		Dot:  fixed.P(x+3, y+12),
	}
	d.DrawString(text)
}
