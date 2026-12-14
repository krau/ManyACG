package vision

import (
	"context"
	"fmt"
	"image"
	"math"
	"slices"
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
	candidates, err := decodeManyACGOutput(values, shape, transform, d.spec.Labels,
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
		kind, displayName, side, exposure := classifyManyACG(label)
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

func prepareLetterboxInput(img image.Image, size int) (*ort.Value, letterboxTransform, error) {
	canvas, transform := letterboxRGBA(img, size)
	inputData := rgbaToNCHW01(canvas)
	input, err := ort.NewTensor([]int64{1, 3, int64(size), int64(size)}, inputData)
	return input, transform, err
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
	return slices.Clone(shape), slices.Clone(values), nil
}

// decodeManyACGOutput decodes the raw Ultralytics-style output
// [1, 4+classes, anchors] of a letterbox-trained model, applies global and
// per-class thresholds and deduplicates boxes per class.
func decodeManyACGOutput(values []float32, shape []int64, transform letterboxTransform, labels []string,
	threshold float64, classThresholds map[string]float64, iouThreshold float64, maxDet int) ([]yoloCandidate, error) {
	if len(shape) != 3 {
		return nil, fmt.Errorf("unsupported model output shape %v", shape)
	}
	if shape[0] < 1 || shape[2] <= 0 || len(labels) == 0 {
		return nil, fmt.Errorf("invalid model output shape %v", shape)
	}
	attributes := int(shape[1])
	boxes := int(shape[2])
	if attributes != 4+len(labels) {
		return nil, fmt.Errorf("model output has %d attributes, want 4+%d", attributes, len(labels))
	}
	if len(values) < attributes*boxes {
		return nil, fmt.Errorf("model output has %d values, expected at least %d", len(values), attributes*boxes)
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

func nonMaximumSuppressionPerClass(candidates []yoloCandidate, iouThreshold float64, maxDet int) []yoloCandidate {
	if len(candidates) == 0 {
		return []yoloCandidate{}
	}
	groups := make(map[int][]yoloCandidate, len(unifiedClasses))
	for _, candidate := range candidates {
		groups[candidate.classID] = append(groups[candidate.classID], candidate)
	}
	kept := make([]yoloCandidate, 0, len(candidates))
	for _, group := range groups {
		sort.SliceStable(group, func(i, j int) bool {
			if group[i].score != group[j].score {
				return group[i].score > group[j].score
			}
			return rectLess(group[i].rect, group[j].rect)
		})
		selected := make([]yoloCandidate, 0, len(group))
		for _, candidate := range group {
			suppressed := false
			for _, keptCandidate := range selected {
				if nmsIoU(candidate.rect, keptCandidate.rect) > iouThreshold {
					suppressed = true
					break
				}
			}
			if suppressed {
				continue
			}
			selected = append(selected, candidate)
		}
		kept = append(kept, selected...)
	}
	sort.SliceStable(kept, func(i, j int) bool {
		if kept[i].score != kept[j].score {
			return kept[i].score > kept[j].score
		}
		if kept[i].classID != kept[j].classID {
			return kept[i].classID < kept[j].classID
		}
		return rectLess(kept[i].rect, kept[j].rect)
	})
	if maxDet > 0 && len(kept) > maxDet {
		kept = kept[:maxDet]
	}
	return kept
}

func rectLess(a, b Rect) bool {
	if a.X1 != b.X1 {
		return a.X1 < b.X1
	}
	if a.Y1 != b.Y1 {
		return a.Y1 < b.Y1
	}
	if a.X2 != b.X2 {
		return a.X2 < b.X2
	}
	return a.Y2 < b.Y2
}

// nmsIoU mirrors imgutils' +1 convention so migrated results stay comparable.
func nmsIoU(a, b Rect) float64 {
	interWidth := math.Max(0, math.Min(a.X2, b.X2)-math.Max(a.X1, b.X1)+1)
	interHeight := math.Max(0, math.Min(a.Y2, b.Y2)-math.Max(a.Y1, b.Y1)+1)
	inter := interWidth * interHeight
	if inter <= 0 {
		return 0
	}
	areaA := (a.X2 - a.X1 + 1) * (a.Y2 - a.Y1 + 1)
	areaB := (b.X2 - b.X1 + 1) * (b.Y2 - b.Y1 + 1)
	union := areaA + areaB - inter
	if union <= 0 {
		return 0
	}
	return inter / union
}
