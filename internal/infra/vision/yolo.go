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
	spec     modelSpec
	session  *ort.Session
	runMu    sync.Mutex
	canvas   *image.RGBA
	inputBuf []float32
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
	return &yoloDetector{
		spec:     spec,
		session:  session,
		canvas:   image.NewRGBA(image.Rect(0, 0, spec.InputSize, spec.InputSize)),
		inputBuf: make([]float32, 3*spec.InputSize*spec.InputSize),
	}, nil
}

func (d *yoloDetector) Close() {
	d.runMu.Lock()
	defer d.runMu.Unlock()
	if d.session != nil {
		d.session.Close()
		d.session = nil
	}
	d.canvas = nil
	d.inputBuf = nil
}

func (d *yoloDetector) Detect(ctx context.Context, img image.Image) ([]Detection, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	candidates, err := d.runAndDecode(img)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	modelVersion := d.spec.Version()
	result := make([]Detection, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.classID < 0 || candidate.classID >= len(d.spec.Labels) {
			continue
		}
		classID := uint8(candidate.classID)
		label, displayName := ClassMeta(classID)
		result = append(result, Detection{
			ClassID:      classID,
			Model:        modelVersion,
			Label:        label,
			DisplayName:  displayName,
			SubjectIndex: -1,
			Confidence:   candidate.score,
			BBox:         normalizeRect(candidate.rect, width, height),
		})
	}
	return result, nil
}

// runAndDecode reuses the detector's NCHW input buffer and decodes the ONNX
// output tensor directly inside runMu before releasing the C OrtValue,
// avoiding both the 4.9 MB input allocation and the 672 KB output copy.
func (d *yoloDetector) runAndDecode(img image.Image) ([]yoloCandidate, error) {
	d.runMu.Lock()
	defer d.runMu.Unlock()

	if d.session == nil {
		return nil, ErrNotEnabled
	}
	size := d.spec.InputSize
	if d.canvas == nil || d.canvas.Bounds().Dx() != size || d.canvas.Bounds().Dy() != size {
		d.canvas = image.NewRGBA(image.Rect(0, 0, size, size))
	}
	if len(d.inputBuf) != 3*size*size {
		d.inputBuf = make([]float32, 3*size*size)
	}
	transform := fillLetterboxNCHW(img, size, d.canvas, d.inputBuf)
	input, err := ort.NewTensor([]int64{1, 3, int64(size), int64(size)}, d.inputBuf)
	if err != nil {
		return nil, err
	}
	defer input.Close()

	outputs, err := d.session.Run(map[string]*ort.Value{d.session.Inputs[0].Name: input})
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, output := range outputs {
			output.Close()
		}
	}()
	output := outputs[d.session.Outputs[0].Name]
	if output == nil {
		return nil, fmt.Errorf("%s model did not return %q", d.spec.Detector, d.session.Outputs[0].Name)
	}
	shape, err := output.GetShape()
	if err != nil {
		return nil, err
	}
	values, err := ort.GetTensorData[float32](output)
	if err != nil {
		return nil, err
	}
	return decodeManyACGOutput(values, shape, transform, d.spec.Labels,
		d.spec.Threshold, d.spec.ClassThresholds, d.spec.IoUThreshold, d.spec.MaxDetections)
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

	var limits [len(unifiedClasses)]float32
	for i, label := range labels {
		if i >= len(limits) {
			break
		}
		limit := threshold
		if perClass, ok := classThresholds[label]; ok && perClass > 0 {
			limit = perClass
		}
		limits[i] = float32(limit)
	}

	candidates := make([]yoloCandidate, 0, 32)
	numClasses := len(labels)
	for i := range boxes {
		classID := 0
		score := values[4*boxes+i]
		for classIndex := 1; classIndex < numClasses; classIndex++ {
			candidateScore := values[(4+classIndex)*boxes+i]
			if candidateScore > score {
				score = candidateScore
				classID = classIndex
			}
		}
		if classID < len(limits) {
			if score < limits[classID] {
				continue
			}
		} else if float64(score) < threshold {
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
		candidates = append(candidates, yoloCandidate{rect: rect, score: float64(score), classID: classID})
	}
	return nonMaximumSuppressionPerClass(candidates, iouThreshold, maxDet), nil
}

func nonMaximumSuppressionPerClass(candidates []yoloCandidate, iouThreshold float64, maxDet int) []yoloCandidate {
	if len(candidates) == 0 {
		return []yoloCandidate{}
	}
	var groups [len(unifiedClasses)][]yoloCandidate
	for _, candidate := range candidates {
		if candidate.classID >= 0 && candidate.classID < len(groups) {
			groups[candidate.classID] = append(groups[candidate.classID], candidate)
		}
	}
	kept := make([]yoloCandidate, 0, len(candidates))
	for i := range groups {
		group := groups[i]
		if len(group) == 0 {
			continue
		}
		sort.SliceStable(group, func(a, b int) bool {
			if group[a].score != group[b].score {
				return group[a].score > group[b].score
			}
			return rectLess(group[a].rect, group[b].rect)
		})
		selected := group[:0]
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
