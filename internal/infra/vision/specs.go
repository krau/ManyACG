package vision

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
)

type modelKind string

const (
	modelKindYOLO    modelKind = "yolo"
	modelKindNudeNet modelKind = "nudenet"
)

type modelSpec struct {
	Detector     string
	Name         string
	Revision     string
	FileName     string
	LocalFile    string
	URL          string
	SHA256       string
	Size         int64
	License      string
	Kind         modelKind
	Labels       []string
	Threshold    float64
	IoUThreshold float64
	InputSize    int

	Letterbox       bool
	MaxDetections   int
	ClassThresholds map[string]float64
}

func (s modelSpec) Version() string {
	revision := s.Revision
	if len(revision) > 12 {
		revision = revision[:12]
	}
	if revision == "" {
		return s.Name
	}
	return s.Name + "@" + revision
}

func (s modelSpec) LocalPath(modelDir string) string {
	if s.LocalFile != "" {
		return s.LocalFile
	}
	return strings.TrimRight(modelDir, "/") + "/" + s.Detector + "/" + s.FileName
}

var builtinModels = map[string]modelSpec{
	"head": {
		Detector: "head", Name: "head_detect_v2.0_s", Revision: "06604feee81983792a57c21081e539c0ae229833",
		FileName: "model.onnx", SHA256: "6679f9b71192298bbf174d82e9e5581c3237b0c3dc67deace7cdbf686b070a00", Size: 44585386,
		License: "MIT", Kind: modelKindYOLO, Labels: []string{"head"}, Threshold: 0.413, IoUThreshold: 0.7, InputSize: 640,
		URL: "https://huggingface.co/deepghs/anime_head_detection/resolve/06604feee81983792a57c21081e539c0ae229833/head_detect_v2.0_s/model.onnx",
	},
	"eye": {
		Detector: "eye", Name: "eye_detect_v1.0_s", Revision: "ba69e3ee3b0b23e7c948994e182f06cd46e534f1",
		FileName: "model.onnx", SHA256: "7c5f0259103cc407e2a0f0b047a51271246b9525d27920315295a54367c5c583", Size: 44583228,
		License: "OpenRAIL", Kind: modelKindYOLO, Labels: []string{"eye"}, Threshold: 0.228, IoUThreshold: 0.3, InputSize: 640,
		URL: "https://huggingface.co/deepghs/anime_eye_detection/resolve/ba69e3ee3b0b23e7c948994e182f06cd46e534f1/eye_detect_v1.0_s/model.onnx",
	},
	"face": {
		Detector: "face", Name: "face_detect_v1.4_s", Revision: "784dc4c0bb692351ddcdbe6131a050b17d3025d5",
		FileName: "model.onnx", SHA256: "403b5bc93b6ff789b7d183418df4a1364049bac00c24acd927604a7ff6891483", Size: 44583229,
		License: "MIT", Kind: modelKindYOLO, Labels: []string{"face"}, Threshold: 0.307, IoUThreshold: 0.7, InputSize: 640,
		URL: "https://huggingface.co/deepghs/anime_face_detection/resolve/784dc4c0bb692351ddcdbe6131a050b17d3025d5/face_detect_v1.4_s/model.onnx",
	},
	"hand": {
		Detector: "hand", Name: "hand_detect_v1.0_s", Revision: "dba2c5bec15fcee9ac4909b244a84e8783cf46a2",
		FileName: "model.onnx", SHA256: "408750ad39645fcdc0c5e774aa45a73941b2e785fc5611fb7d3d9790a41899c0", Size: 44583229,
		License: "OpenRAIL", Kind: modelKindYOLO, Labels: []string{"hand"}, Threshold: 0.395, IoUThreshold: 0.7, InputSize: 640,
		URL: "https://huggingface.co/deepghs/anime_hand_detection/resolve/dba2c5bec15fcee9ac4909b244a84e8783cf46a2/hand_detect_v1.0_s/model.onnx",
	},
	"halfbody": {
		Detector: "halfbody", Name: "halfbody_detect_v1.0_s", Revision: "95e21f43f13403930a78a87002f63b6d94c829e8",
		FileName: "model.onnx", SHA256: "8c8d5650e7f1d5e79fbee820308836b50552e34091e7d625d551cf9627d9f2b4", Size: 44583233,
		License: "OpenRAIL", Kind: modelKindYOLO, Labels: []string{"halfbody"}, Threshold: 0.577, IoUThreshold: 0.7, InputSize: 640,
		URL: "https://huggingface.co/deepghs/anime_halfbody_detection/resolve/95e21f43f13403930a78a87002f63b6d94c829e8/halfbody_detect_v1.0_s/model.onnx",
	},
	"person": {
		Detector: "person", Name: "person_detect_v1.1_s", Revision: "e39c744c22432ad01f91dd254fe2b02c8d878b8c",
		FileName: "model.onnx", SHA256: "02972c0401cd77e1a5f05eee480d9e6455e14fafd8df50f4b80ecaf47263f1de", Size: 44583231,
		License: "MIT", Kind: modelKindYOLO, Labels: []string{"person"}, Threshold: 0.384, IoUThreshold: 0.5, InputSize: 640,
		URL: "https://huggingface.co/deepghs/anime_person_detection/resolve/e39c744c22432ad01f91dd254fe2b02c8d878b8c/person_detect_v1.1_s/model.onnx",
	},
	"censor": {
		Detector: "censor", Name: "censor_detect_v1.0_s", Revision: "0cf62fd6b28213b40ae0c0055f92e7ae6a96bdc2",
		FileName: "model.onnx", SHA256: "2c2524824d7d320c5619a0a73702a2e2186f619067c823d211e94f7cfe489cba", Size: 44586353,
		License: "MIT", Kind: modelKindYOLO, Labels: []string{"nipple_f", "penis", "pussy"}, Threshold: 0.238, IoUThreshold: 0.7, InputSize: 640,
		URL: "https://huggingface.co/deepghs/anime_censor_detection/resolve/0cf62fd6b28213b40ae0c0055f92e7ae6a96bdc2/censor_detect_v1.0_s/model.onnx",
	},
	"nudenet": {
		Detector: "nudenet", Name: "nudenet_320n", Revision: "44956a0587943016350c7815f9e0dec089d45cae",
		FileName: "320n.onnx", SHA256: "c15d8273adad2d0a92f014cc69ab2d6c311a06777a55545f2c4eb46f51911f0f", Size: 12150158,
		License: "Apache-2.0", Kind: modelKindNudeNet, Threshold: 0.25, IoUThreshold: 0.45, InputSize: 320,
		Labels: []string{
			"FEMALE_GENITALIA_COVERED", "FACE_FEMALE", "BUTTOCKS_EXPOSED",
			"FEMALE_BREAST_EXPOSED", "FEMALE_GENITALIA_EXPOSED", "MALE_BREAST_EXPOSED",
			"ANUS_EXPOSED", "FEET_EXPOSED", "BELLY_COVERED", "FEET_COVERED",
			"ARMPITS_COVERED", "ARMPITS_EXPOSED", "FACE_MALE", "BELLY_EXPOSED",
			"MALE_GENITALIA_EXPOSED", "ANUS_COVERED", "FEMALE_BREAST_COVERED", "BUTTOCKS_COVERED",
		},
		URL: "https://huggingface.co/deepghs/nudenet_onnx/resolve/44956a0587943016350c7815f9e0dec089d45cae/320n.onnx",
	},
	"booru": {
		Detector: "booru", Name: "yolov8s_aa11", Revision: "0b38996f5c4dd9c391596c5d5579f44b1b8bc083",
		FileName: "model.onnx", SHA256: "c98f041060ff55ba03b67612c44b9e2867e8056a0c26ae170b8fb14dfa0b2ac3", Size: 44610636,
		License: "MIT", Kind: modelKindYOLO, Threshold: 0.25, IoUThreshold: 0.7, InputSize: 640,
		Labels: []string{
			"head", "bust", "boob", "shld", "sideb", "belly", "nopan", "butt",
			"ass", "split", "sprd", "vsplt", "vsprd", "hip", "wing", "feral",
			"hdrago", "hpony", "hfox", "hrabb", "hcat", "hbear", "jacko", "jackx",
			"hhorse", "hbird",
		},
		URL: "https://huggingface.co/deepghs/booru_yolo/resolve/0b38996f5c4dd9c391596c5d5579f44b1b8bc083/yolov8s_aa11/model.onnx",
	},
}

func specsForConfig(cfg runtimecfg.VisionConfig) ([]modelSpec, error) {
	if cfg.NormalizedEngine() == runtimecfg.VisionEngineDistill {
		spec, err := distillSpec(cfg)
		if err != nil {
			return nil, err
		}
		return []modelSpec{spec}, nil
	}
	enabled := cfg.EnabledDetectorSet()
	if cfg.NormalizedEngine() == runtimecfg.VisionEngineTeacher16 {
		detectors := runtimecfg.VisionDetectorNames()
		enabled = make(map[string]struct{}, len(detectors))
		for _, detector := range detectors {
			enabled[detector] = struct{}{}
		}
	}
	var specs []modelSpec
	for detector := range enabled {
		spec, ok := builtinModels[detector]
		if !ok {
			return nil, fmt.Errorf("unknown object detector %q", detector)
		}
		if override, ok := cfg.Overrides[detector]; ok {
			if override.ModelPath != "" {
				spec.LocalFile = override.ModelPath
				spec.URL = ""
				spec.SHA256 = ""
				spec.Size = 0
			}
			if override.Threshold > 0 {
				spec.Threshold = override.Threshold
			}
			if override.IoUThreshold > 0 {
				spec.IoUThreshold = override.IoUThreshold
			}
			if override.MaxInferenceSize > 0 {
				spec.InputSize = override.MaxInferenceSize
			}
		}
		specs = append(specs, spec)
	}
	slices.SortFunc(specs, func(a, b modelSpec) int {
		order := map[string]int{
			"person": 0, "head": 1, "face": 2, "eye": 3, "hand": 4,
			"halfbody": 5, "censor": 6, "nudenet": 7, "booru": 8,
		}
		return order[a.Detector] - order[b.Detector]
	})
	return specs, nil
}

// PipelineVersion returns the configured version or a deterministic fingerprint
// of the active detectors and model variants. Existing pictures are re-queued
// automatically when the model set or thresholds change.
func PipelineVersion(cfg runtimecfg.VisionConfig) (string, error) {
	if cfg.PipelineVersion != "" {
		return cfg.PipelineVersion, nil
	}
	specs, err := specsForConfig(cfg)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	if cfg.NormalizedEngine() == runtimecfg.VisionEngineLegacy {
		for _, spec := range specs {
			_, _ = fmt.Fprintf(hash, "%s|%s|%s|%.8f|%.8f|%d;",
				spec.Detector, spec.Name, spec.Revision, spec.Threshold, spec.IoUThreshold, spec.InputSize)
		}
		return "objects-" + hex.EncodeToString(hash.Sum(nil))[:12], nil
	}
	_, _ = fmt.Fprintf(hash, "engine=%s;", cfg.NormalizedEngine())
	for _, spec := range specs {
		_, _ = fmt.Fprintf(hash, "%s|%s|%s|%.8f|%.8f|%d|%t|%d;",
			spec.Detector, spec.Name, spec.Revision, spec.Threshold, spec.IoUThreshold,
			spec.InputSize, spec.Letterbox, spec.MaxDetections)
	}
	_, _ = fmt.Fprintf(hash, "nms=%.8f|%d;", cfg.DistillIoUThreshold(), cfg.DistillMaxDet())
	labels := make([]string, 0, len(cfg.ClassThresholds))
	for label := range cfg.ClassThresholds {
		labels = append(labels, label)
	}
	slices.Sort(labels)
	for _, label := range labels {
		_, _ = fmt.Fprintf(hash, "class:%s=%.8f;", label, cfg.ClassThresholds[label])
	}
	return "objects-" + hex.EncodeToString(hash.Sum(nil))[:12], nil
}

func distillSpec(cfg runtimecfg.VisionConfig) (modelSpec, error) {
	for label := range cfg.ClassThresholds {
		if _, ok := unifiedClassIndex[label]; !ok {
			return modelSpec{}, fmt.Errorf("vision.class_thresholds contains unknown class %q", label)
		}
	}
	thresholds := make(map[string]float64, len(cfg.ClassThresholds))
	for label, threshold := range cfg.ClassThresholds {
		thresholds[label] = threshold
	}
	spec := modelSpec{
		Detector:        "distill",
		Name:            "yolo26m_v2",
		FileName:        "model.onnx",
		Kind:            modelKindYOLO,
		Labels:          unifiedLabels(),
		Threshold:       cfg.DistillThreshold(),
		IoUThreshold:    cfg.DistillIoUThreshold(),
		InputSize:       640,
		Letterbox:       true,
		MaxDetections:   cfg.DistillMaxDet(),
		ClassThresholds: thresholds,
	}
	if cfg.Distill.ModelPath != "" {
		spec.LocalFile = cfg.Distill.ModelPath
	}
	if cfg.Distill.SHA256 != "" {
		spec.SHA256 = strings.ToLower(strings.TrimSpace(cfg.Distill.SHA256))
		spec.Revision = spec.SHA256
	}
	return spec, nil
}
