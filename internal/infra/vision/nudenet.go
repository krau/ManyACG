package vision

import (
	"context"
	"fmt"
	"image"
	"image/draw"
	"strings"
	"sync"

	ort "github.com/getcharzp/onnxruntime_purego"
)

type nudeNetDetector struct {
	spec    modelSpec
	session *ort.Session
	runMu   sync.Mutex
}

func newNudeNetDetector(engine *ort.Engine, spec modelSpec, modelPath string, sessionConfig detectorSessionConfig) (*nudeNetDetector, error) {
	options, err := newDetectorSessionOptions(engine, sessionConfig)
	if err != nil {
		return nil, err
	}
	defer options.Close()
	session, err := engine.NewSession(modelPath, options)
	if err != nil {
		return nil, fmt.Errorf("load NudeNet model: %w", err)
	}
	if len(session.Inputs) == 0 || len(session.Outputs) == 0 {
		session.Close()
		return nil, fmt.Errorf("NudeNet model has no input or output")
	}
	return &nudeNetDetector{spec: spec, session: session}, nil
}

func (d *nudeNetDetector) Close() {
	if d.session != nil {
		d.session.Close()
	}
}

func (d *nudeNetDetector) Detect(ctx context.Context, img image.Image) ([]Detection, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bounds := img.Bounds()
	maxSize := max(bounds.Dx(), bounds.Dy())
	if maxSize <= 0 {
		return []Detection{}, nil
	}
	square := image.NewRGBA(image.Rect(0, 0, maxSize, maxSize))
	flattened := flattenOnWhite(img)
	draw.Draw(square, image.Rect(0, 0, bounds.Dx(), bounds.Dy()), flattened, image.Point{}, draw.Src)
	resized := resizeBilinear(square, d.spec.InputSize, d.spec.InputSize)
	inputData := rgbaToNCHW01(resized)
	input, err := ort.NewTensor(
		[]int64{1, 3, int64(d.spec.InputSize), int64(d.spec.InputSize)},
		inputData,
	)
	if err != nil {
		return nil, err
	}
	defer input.Close()

	// Keep NudeNet session execution serialized. It is a small model, and this
	// avoids rare cross-worker output anomalies while YOLO sessions stay parallel.
	shape, values, err := d.runAndRead(input)
	if err != nil {
		return nil, err
	}
	candidates, err := decodeNudeNetOutput(values, shape, d.spec.InputSize, maxSize,
		len(d.spec.Labels), d.spec.Threshold, d.spec.IoUThreshold)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	result := make([]Detection, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.classID < 0 || candidate.classID >= len(d.spec.Labels) {
			continue
		}
		label := d.spec.Labels[candidate.classID]
		kind, displayName, side, exposure := classify(d.spec.Detector, label)
		attributes := map[string]any{}
		if strings.HasPrefix(label, "FACE_FEMALE") {
			attributes["gender"] = "female"
		} else if strings.HasPrefix(label, "FACE_MALE") {
			attributes["gender"] = "male"
		}
		if exposure != "" {
			attributes["coverage"] = exposure
		}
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
			BBox:         normalizeRect(candidate.rect, bounds.Dx(), bounds.Dy()),
			Attributes:   attributes,
		})
	}
	return result, nil
}

func (d *nudeNetDetector) runAndRead(input *ort.Value) ([]int64, []float32, error) {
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
		return nil, nil, fmt.Errorf("NudeNet did not return %q", d.session.Outputs[0].Name)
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

func decodeNudeNetOutput(values []float32, shape []int64, inputSize, globalSize, classCount int,
	threshold, iouThreshold float64) ([]yoloCandidate, error) {
	if len(shape) != 3 {
		return nil, fmt.Errorf("unsupported NudeNet output shape %v", shape)
	}
	if shape[0] < 1 || shape[1] != int64(4+classCount) || shape[2] <= 0 {
		return nil, fmt.Errorf("unexpected NudeNet output shape %v", shape)
	}
	attributes := int(shape[1])
	boxes := int(shape[2])
	if len(values) < attributes*boxes {
		return nil, fmt.Errorf("NudeNet output has %d values, expected %d", len(values), attributes*boxes)
	}
	ratio := float64(globalSize) / float64(inputSize)
	candidates := make([]yoloCandidate, 0, 64)
	for i := 0; i < boxes; i++ {
		classID := 0
		score := float64(values[4*boxes+i])
		for classIndex := 1; classIndex < classCount; classIndex++ {
			candidateScore := float64(values[(4+classIndex)*boxes+i])
			if candidateScore > score {
				score = candidateScore
				classID = classIndex
			}
		}
		if score < threshold {
			continue
		}
		cx := float64(values[i]) * ratio
		cy := float64(values[boxes+i]) * ratio
		width := float64(values[2*boxes+i]) * ratio
		height := float64(values[3*boxes+i]) * ratio
		rect := Rect{
			X1: cx - width/2,
			Y1: cy - height/2,
			X2: cx + width/2,
			Y2: cy + height/2,
		}
		rect = clipRect(rect, float64(globalSize), float64(globalSize))
		if !validRect(rect) {
			continue
		}
		candidates = append(candidates, yoloCandidate{rect: rect, score: score, classID: classID})
	}
	return nonMaximumSuppression(candidates, iouThreshold, 100), nil
}
