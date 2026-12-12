package cmd

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"os"
	"strings"
	"time"

	_ "github.com/gen2brain/avif"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/vision"
	"github.com/spf13/cobra"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
	_ "golang.org/x/image/webp"
)

var (
	annotateInput     string
	annotateOutput    string
	annotateDetectors []string
	annotateLineWidth int
	annotateLabels    bool
	annotateFill      bool
	annotateMaxSide   int
)

var visionAnnotateCmd = &cobra.Command{
	Use:         "annotate",
	Short:       "Run object detection on one image and draw labeled regions",
	Annotations: map[string]string{mainCommandAnnotation: "true"},
	RunE: func(cmd *cobra.Command, args []string) error {
		if annotateInput == "" || annotateOutput == "" {
			return fmt.Errorf("--input and --output are required")
		}
		cfg := runtimecfg.Get()
		cfg.Vision.Enable = true
		if len(annotateDetectors) > 0 {
			cfg.Vision.Detectors = annotateDetectors
		}
		totalStarted := time.Now()
		loadStarted := time.Now()
		engine, err := vision.Init(cmd.Context(), cfg.Vision)
		if err != nil {
			return err
		}
		defer engine.Close()
		loadDuration := time.Since(loadStarted)

		decodeStarted := time.Now()
		input, err := os.Open(annotateInput)
		if err != nil {
			return err
		}
		img, _, err := image.Decode(input)
		input.Close()
		if err != nil {
			return err
		}
		decodeDuration := time.Since(decodeStarted)
		inferenceStarted := time.Now()
		detections, err := engine.Analyze(cmd.Context(), img)
		if err != nil {
			return err
		}
		inferenceDuration := time.Since(inferenceStarted)
		renderStarted := time.Now()
		renderSource := resizeForAnnotation(img, annotateMaxSide)
		output := drawDetections(renderSource, detections, max(1, annotateLineWidth), annotateLabels, annotateFill)
		file, err := os.Create(annotateOutput)
		if err != nil {
			return err
		}
		if err := png.Encode(file, output); err != nil {
			file.Close()
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
		fmt.Printf("wrote %s with %d detections\n", annotateOutput, len(detections))
		fmt.Printf("timing: load=%s decode=%s inference=%s render+encode=%s total=%s\n",
			loadDuration, decodeDuration, inferenceDuration, time.Since(renderStarted), time.Since(totalStarted))
		if peakRSS := processPeakRSSKB(); peakRSS > 0 {
			fmt.Printf("peak_rss: %.1f MiB\n", float64(peakRSS)/1024)
		}
		counts := make(map[string]int)
		for _, detection := range detections {
			counts[detection.Kind]++
		}
		fmt.Printf("counts: %v\n", counts)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(visionCmd)
	visionCmd.AddCommand(visionAnnotateCmd)
	visionAnnotateCmd.Flags().StringVarP(&annotateInput, "input", "i", "", "input image path")
	visionAnnotateCmd.Flags().StringVarP(&annotateOutput, "output", "o", "", "output PNG path")
	visionAnnotateCmd.Flags().StringSliceVar(&annotateDetectors, "detectors", nil, "override enabled detectors")
	visionAnnotateCmd.Flags().IntVar(&annotateLineWidth, "line-width", 4, "bounding box line width")
	visionAnnotateCmd.Flags().BoolVar(&annotateLabels, "labels", true, "draw labels")
	visionAnnotateCmd.Flags().BoolVar(&annotateFill, "fill", false, "fill detected regions")
	visionAnnotateCmd.Flags().IntVar(&annotateMaxSide, "max-side", 1800, "maximum rendered image side, 0 keeps the original")
}

func resizeForAnnotation(src image.Image, maxSide int) image.Image {
	if maxSide <= 0 {
		return src
	}
	bounds := src.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= maxSide && height <= maxSide {
		return src
	}
	scale := float64(maxSide) / float64(max(width, height))
	targetWidth := max(1, int(float64(width)*scale))
	targetHeight := max(1, int(float64(height)*scale))
	dst := image.NewRGBA(image.Rect(0, 0, targetWidth, targetHeight))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, bounds, xdraw.Src, nil)
	return dst
}

func drawDetections(src image.Image, detections []vision.Detection, lineWidth int, labels, withFill bool) *image.RGBA {
	bounds := src.Bounds()
	output := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(output, output.Bounds(), src, bounds.Min, draw.Src)
	occupiedLabels := make([]image.Rectangle, 0, len(detections))
	for _, detection := range detections {
		rect := image.Rect(
			int(detection.BBox.X1*float64(bounds.Dx())),
			int(detection.BBox.Y1*float64(bounds.Dy())),
			int(detection.BBox.X2*float64(bounds.Dx())),
			int(detection.BBox.Y2*float64(bounds.Dy())),
		)
		rect = rect.Intersect(output.Bounds())
		if rect.Empty() {
			continue
		}
		line, fillColor := detectionColor(detection.Kind)
		if withFill {
			draw.Draw(output, rect, image.NewUniform(fillColor), image.Point{}, draw.Over)
		}
		drawRectangleOutline(output, rect, line, lineWidth)
		if labels {
			label := detectionLabel(detection)
			if detection.SubjectIndex >= 0 {
				label += fmt.Sprintf(" s%d", detection.SubjectIndex)
			}
			if labelRect, ok := drawLabel(output, rect, label, line, occupiedLabels); ok {
				occupiedLabels = append(occupiedLabels, labelRect)
			}
		}
	}
	return output
}

func detectionLabel(detection vision.Detection) string {
	if strings.EqualFold(detection.Kind, detection.Label) {
		return fmt.Sprintf("%s %.2f", detection.Kind, detection.Confidence)
	}
	return fmt.Sprintf("%s / %s %.2f", detection.Kind, detection.Label, detection.Confidence)
}

func drawRectangleOutline(dst *image.RGBA, rect image.Rectangle, c color.Color, width int) {
	if width <= 0 {
		return
	}
	top := image.Rect(rect.Min.X, rect.Min.Y, rect.Max.X, min(rect.Max.Y, rect.Min.Y+width))
	bottom := image.Rect(rect.Min.X, max(rect.Min.Y, rect.Max.Y-width), rect.Max.X, rect.Max.Y)
	left := image.Rect(rect.Min.X, rect.Min.Y, min(rect.Max.X, rect.Min.X+width), rect.Max.Y)
	right := image.Rect(max(rect.Min.X, rect.Max.X-width), rect.Min.Y, rect.Max.X, rect.Max.Y)
	for _, edge := range []image.Rectangle{top, bottom, left, right} {
		draw.Draw(dst, edge, image.NewUniform(c), image.Point{}, draw.Src)
	}
}

func drawLabel(dst *image.RGBA, rect image.Rectangle, text string, c color.Color,
	occupied []image.Rectangle,
) (image.Rectangle, bool) {
	face := basicfont.Face7x13
	width := font.MeasureString(face, text).Ceil() + 6
	height := face.Metrics().Height.Ceil() + 4
	labelRect, ok := findLabelRect(dst.Bounds(), rect, width, height, occupied)
	if !ok {
		return image.Rectangle{}, false
	}
	draw.Draw(dst, labelRect, image.NewUniform(color.NRGBA{A: 210}), image.Point{}, draw.Over)
	drawer := &font.Drawer{
		Dst:  dst,
		Src:  image.NewUniform(c),
		Face: face,
		Dot:  fixed.P(labelRect.Min.X+3, labelRect.Min.Y+2),
	}
	drawer.DrawString(text)
	return labelRect, true
}

func findLabelRect(bounds, box image.Rectangle, width, height int, occupied []image.Rectangle) (image.Rectangle, bool) {
	startY := box.Min.Y - height
	if startY < bounds.Min.Y {
		startY = box.Min.Y
	}
	xPositions := []int{box.Min.X, box.Max.X - width}
	for _, x := range xPositions {
		if x < bounds.Min.X {
			x = bounds.Min.X
		}
		if x+width > bounds.Max.X {
			x = bounds.Max.X - width
		}
		for offset := 0; offset < height*8; offset += height + 2 {
			y := startY + offset
			candidate := image.Rect(x, y, x+width, y+height)
			if !candidate.In(bounds) {
				continue
			}
			overlaps := false
			for _, used := range occupied {
				if candidate.Overlaps(used) {
					overlaps = true
					break
				}
			}
			if !overlaps {
				return candidate, true
			}
		}
	}
	return image.Rectangle{}, false
}

func detectionColor(kind string) (color.RGBA, color.NRGBA) {
	var line color.RGBA
	switch kind {
	case "person":
		line = color.RGBA{R: 245, G: 245, B: 245, A: 255}
	case "head":
		line = color.RGBA{R: 255, G: 92, B: 92, A: 255}
	case "face":
		line = color.RGBA{R: 255, G: 170, B: 60, A: 255}
	case "eye":
		line = color.RGBA{R: 255, G: 230, B: 70, A: 255}
	case "hand":
		line = color.RGBA{R: 80, G: 220, B: 255, A: 255}
	case "feet":
		line = color.RGBA{R: 80, G: 140, B: 255, A: 255}
	case "censor":
		line = color.RGBA{R: 255, G: 80, B: 220, A: 255}
	default:
		line = color.RGBA{R: 150, G: 255, B: 140, A: 255}
	}
	return line, color.NRGBA{R: line.R, G: line.G, B: line.B, A: 38}
}
