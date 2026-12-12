package vision

import (
	"context"
	"fmt"
	"image"
	"math"
	"sort"
	"sync"

	ort "github.com/getcharzp/onnxruntime_purego"
)

type yoloDetector struct {
	spec    modelSpec
	session *ort.Session
	runMu   sync.Mutex
}

type yoloCandidate struct {
	rect    Rect
	score   float64
	classID int
}

func newYOLODetector(engine *ort.Engine, spec modelSpec, modelPath string, sessionConfig detectorSessionConfig) (*yoloDetector, error) {
	options, err := newDetectorSessionOptions(engine, sessionConfig)
	if err != nil {
		return nil, err
	}
	defer options.Close()
	session, err := engine.NewSession(modelPath, options)
	if err != nil {
		return nil, fmt.Errorf("load %s model: %w", spec.Detector, err)
	}
	if len(session.Inputs) == 0 || len(session.Outputs) == 0 {
		session.Close()
		return nil, fmt.Errorf("%s model has no input or output", spec.Detector)
	}
	return &yoloDetector{spec: spec, session: session}, nil
}

func (d *yoloDetector) Close() {
	if d.session != nil {
		d.session.Close()
	}
}

func (d *yoloDetector) Detect(ctx context.Context, img image.Image) ([]Detection, error) {
	input, err := prepareYOLOInput(img, d.spec.InputSize)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	return d.detectWithInput(ctx, img, input)
}

func prepareYOLOInput(img image.Image, size int) (*ort.Value, error) {
	resized := resizeRGBA(img, size, size)
	inputData := rgbaToNCHW01(resized)
	return ort.NewTensor([]int64{1, 3, int64(size), int64(size)}, inputData)
}

func prepareLetterboxInput(img image.Image, size int) (*ort.Value, letterboxTransform, error) {
	canvas, transform := letterboxRGBA(img, size)
	inputData := rgbaToNCHW01(canvas)
	input, err := ort.NewTensor([]int64{1, 3, int64(size), int64(size)}, inputData)
	return input, transform, err
}

// detectLetterbox runs a single-class-space distill model that was trained with
// aspect-preserving letterbox preprocessing.
func (d *yoloDetector) detectLetterbox(ctx context.Context, img image.Image) ([]Detection, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	input, transform, err := prepareLetterboxInput(img, d.spec.InputSize)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	shape, values, err := d.runAndRead(input)
	if err != nil {
		return nil, err
	}
	candidates, err := decodeDistillOutput(values, shape, transform, d.spec.Labels,
		d.spec.Threshold, d.spec.ClassThresholds, d.spec.IoUThreshold, d.spec.MaxDetections)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	result := make([]Detection, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.classID < 0 || candidate.classID >= len(d.spec.Labels) {
			continue
		}
		label := d.spec.Labels[candidate.classID]
		kind, displayName, side, exposure := classifyUnified(label)
		result = append(result, Detection{
			Detector:     d.spec.Detector,
			Model:        d.spec.Version(),
			Label:        label,
			Kind:         kind,
			DisplayName:  displayName,
			Side:         side,
			Exposure:     exposure,
			SubjectIndex: -1,
			Confidence:   candidate.score,
			BBox:         normalizeRect(candidate.rect, width, height),
		})
	}
	return result, nil
}

func (d *yoloDetector) detectWithInput(ctx context.Context, img image.Image, input *ort.Value) ([]Detection, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	size := d.spec.InputSize
	shape, values, err := d.runAndRead(input)
	if err != nil {
		return nil, err
	}
	candidates, err := decodeYOLOOutput(values, shape, size, img.Bounds().Dx(), img.Bounds().Dy(),
		d.spec.Labels, d.spec.Threshold, d.spec.IoUThreshold)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	result := make([]Detection, 0, len(candidates))
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	for _, candidate := range candidates {
		if candidate.classID < 0 || candidate.classID >= len(d.spec.Labels) {
			continue
		}
		label := d.spec.Labels[candidate.classID]
		kind, displayName, side, exposure := classify(d.spec.Detector, label)
		result = append(result, Detection{
			Detector:     d.spec.Detector,
			Model:        d.spec.Version(),
			Label:        label,
			Kind:         kind,
			DisplayName:  displayName,
			Side:         side,
			Exposure:     exposure,
			SubjectIndex: -1,
			Confidence:   candidate.score,
			BBox:         normalizeRect(candidate.rect, width, height),
		})
	}
	return result, nil
}

func (d *yoloDetector) runAndRead(input *ort.Value) ([]int64, []float32, error) {
	// The purego bindings expose session output buffers that can be reused by a
	// concurrent Run. Keep Run and the tensor copy under one per-session lock.
	d.runMu.Lock()
	defer d.runMu.Unlock()

	outputs, err := d.session.Run(map[string]*ort.Value{d.session.Inputs[0].Name: input})
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		for _, output := range outputs {
			output.Close()
		}
	}()
	output := outputs[d.session.Outputs[0].Name]
	if output == nil {
		return nil, nil, fmt.Errorf("%s model did not return %q", d.spec.Detector, d.session.Outputs[0].Name)
	}
	shape, err := output.GetShape()
	if err != nil {
		return nil, nil, err
	}
	values, err := ort.GetTensorData[float32](output)
	if err != nil {
		return nil, nil, err
	}
	return shape, values, nil
}

func decodeYOLOOutput(values []float32, shape []int64, inputSize, imageWidth, imageHeight int,
	labels []string, confidenceThreshold, iouThreshold float64) ([]yoloCandidate, error) {
	if len(shape) != 3 {
		return nil, fmt.Errorf("unsupported YOLO output shape %v", shape)
	}
	if shape[0] < 1 || shape[1] < 5 || shape[2] <= 0 {
		return nil, fmt.Errorf("invalid YOLO output shape %v", shape)
	}
	attributes := int(shape[1])
	boxes := int(shape[2])
	if attributes-4 != len(labels) {
		return nil, fmt.Errorf("YOLO output has %d classes, model declares %d", attributes-4, len(labels))
	}
	if len(values) < attributes*boxes {
		return nil, fmt.Errorf("YOLO output has %d values, expected at least %d", len(values), attributes*boxes)
	}

	candidates := make([]yoloCandidate, 0, 64)
	for i := 0; i < boxes; i++ {
		classID := 0
		score := float64(values[4*boxes+i])
		for classIndex := 1; classIndex < len(labels); classIndex++ {
			candidateScore := float64(values[(4+classIndex)*boxes+i])
			if candidateScore > score {
				score = candidateScore
				classID = classIndex
			}
		}
		if score < confidenceThreshold {
			continue
		}
		cx := float64(values[i])
		cy := float64(values[boxes+i])
		width := float64(values[2*boxes+i])
		height := float64(values[3*boxes+i])
		rect := Rect{
			X1: (cx - width/2) / float64(inputSize) * float64(imageWidth),
			Y1: (cy - height/2) / float64(inputSize) * float64(imageHeight),
			X2: (cx + width/2) / float64(inputSize) * float64(imageWidth),
			Y2: (cy + height/2) / float64(inputSize) * float64(imageHeight),
		}
		rect = clipRect(rect, float64(imageWidth), float64(imageHeight))
		if !validRect(rect) {
			continue
		}
		candidates = append(candidates, yoloCandidate{rect: rect, score: score, classID: classID})
	}
	return nonMaximumSuppression(candidates, iouThreshold, 0), nil
}

// decodeDistillOutput decodes the raw Ultralytics-style output
// [1, 4+classes, anchors] of a letterbox-trained model, applies global and
// per-class thresholds and deduplicates boxes per class.
func decodeDistillOutput(values []float32, shape []int64, transform letterboxTransform, labels []string,
	threshold float64, classThresholds map[string]float64, iouThreshold float64, maxDet int) ([]yoloCandidate, error) {
	if len(shape) != 3 {
		return nil, fmt.Errorf("unsupported distill output shape %v", shape)
	}
	if shape[0] < 1 || shape[2] <= 0 || len(labels) == 0 {
		return nil, fmt.Errorf("invalid distill output shape %v", shape)
	}
	attributes := int(shape[1])
	boxes := int(shape[2])
	if attributes != 4+len(labels) {
		return nil, fmt.Errorf("distill output has %d attributes, want 4+%d", attributes, len(labels))
	}
	if len(values) < attributes*boxes {
		return nil, fmt.Errorf("distill output has %d values, expected at least %d", len(values), attributes*boxes)
	}

	candidates := make([]yoloCandidate, 0, 64)
	for i := range boxes {
		classID := 0
		score := float64(values[4*boxes+i])
		for classIndex := 1; classIndex < len(labels); classIndex++ {
			candidateScore := float64(values[(4+classIndex)*boxes+i])
			if candidateScore > score {
				score = candidateScore
				classID = classIndex
			}
		}
		limit := threshold
		if perClass, ok := classThresholds[labels[classID]]; ok && perClass > 0 {
			limit = perClass
		}
		if score < limit {
			continue
		}
		centerX := float64(values[i])
		centerY := float64(values[boxes+i])
		boxWidth := float64(values[2*boxes+i])
		boxHeight := float64(values[3*boxes+i])
		rect := transform.mapRect(Rect{
			X1: centerX - boxWidth/2,
			Y1: centerY - boxHeight/2,
			X2: centerX + boxWidth/2,
			Y2: centerY + boxHeight/2,
		})
		rect = clipRect(rect, float64(transform.SourceWidth), float64(transform.SourceHeight))
		if !validRect(rect) {
			continue
		}
		candidates = append(candidates, yoloCandidate{rect: rect, score: score, classID: classID})
	}
	return nonMaximumSuppressionPerClass(candidates, iouThreshold, maxDet), nil
}

func nonMaximumSuppression(candidates []yoloCandidate, iouThreshold float64, topK int) []yoloCandidate {
	if len(candidates) == 0 {
		return []yoloCandidate{}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].score > candidates[j].score
	})
	limit := len(candidates)
	if topK > 0 && topK < limit {
		limit = topK
	}
	kept := make([]yoloCandidate, 0, min(limit, 64))
	for _, candidate := range candidates {
		suppressed := false
		for _, selected := range kept {
			if nmsIoU(candidate.rect, selected.rect) > iouThreshold {
				suppressed = true
				break
			}
		}
		if suppressed {
			continue
		}
		kept = append(kept, candidate)
		if len(kept) >= limit {
			break
		}
	}
	return kept
}

// nmsIoU mirrors imgutils' +1 convention so migrated results stay comparable.
func nmsIoU(a, b Rect) float64 {
	interWidth := math.Max(0, math.Min(a.X2, b.X2)-math.Max(a.X1, b.X1)+1)
	interHeight := math.Max(0, math.Min(a.Y2, b.Y2)-math.Max(a.Y1, b.Y1)+1)
	inter := interWidth * interHeight
	areaA := (a.X2 - a.X1 + 1) * (a.Y2 - a.Y1 + 1)
	areaB := (b.X2 - b.X1 + 1) * (b.Y2 - b.Y1 + 1)
	union := areaA + areaB - inter
	if union <= 0 {
		return 0
	}
	return inter / union
}
