package vision

import "sort"

// unifiedClass is one of the sixteen anatomical classes shared by the
// teacher16 and distill engines.
type unifiedClass struct {
	ID          int
	Label       string
	DisplayName string
}

var unifiedClasses = []unifiedClass{
	{0, "person", "Person"},
	{1, "halfbody", "Upper Body"},
	{2, "head", "Head"},
	{3, "face", "Face"},
	{4, "eye", "Eye"},
	{5, "shoulder", "Shoulder"},
	{6, "armpit", "Armpit"},
	{7, "bust", "Bust"},
	{8, "nipple", "Nipple"},
	{9, "belly", "Belly"},
	{10, "hand", "Hand"},
	{11, "hip", "Hip"},
	{12, "buttocks", "Buttocks"},
	{13, "genitalia", "Genitalia"},
	{14, "anus", "Anus"},
	{15, "foot", "Foot"},
}

var unifiedClassIndex = func() map[string]unifiedClass {
	index := make(map[string]unifiedClass, len(unifiedClasses))
	for _, class := range unifiedClasses {
		index[class.Label] = class
	}
	return index
}()

// teacherClassMap maps "<detector>/<label>" from the legacy teacher models to
// the unified class id. Labels absent from this map are discarded by the
// teacher16 engine.
var teacherClassMap = map[string]int{
	"person/person":     0,
	"halfbody/halfbody": 1,
	"head/head":         2,
	"face/face":         3,
	"eye/eye":           4,
	"booru/shld":        5,

	"nudenet/ARMPITS_EXPOSED": 6,
	"nudenet/ARMPITS_COVERED": 6,

	"booru/bust":                       7,
	"censor/nipple_f":                  8,
	"booru/belly":                      9,
	"hand/hand":                        10,
	"booru/hip":                        11,
	"booru/ass":                        12,
	"booru/butt":                       12,
	"censor/pussy":                     13,
	"censor/penis":                     13,
	"nudenet/FEMALE_GENITALIA_EXPOSED": 13,
	"nudenet/FEMALE_GENITALIA_COVERED": 13,
	"nudenet/MALE_GENITALIA_EXPOSED":   13,
	"nudenet/ANUS_EXPOSED":             14,
	"nudenet/ANUS_COVERED":             14,
	"nudenet/FEET_EXPOSED":             15,
	"nudenet/FEET_COVERED":             15,
}

func unifiedLabels() []string {
	labels := make([]string, len(unifiedClasses))
	for _, class := range unifiedClasses {
		labels[class.ID] = class.Label
	}
	return labels
}

func teacherUnifiedClassID(detector, label string) (int, bool) {
	classID, ok := teacherClassMap[detector+"/"+label]
	return classID, ok
}

// classifyUnified returns the detection fields for one of the sixteen classes.
// The split exposed/covered semantics of the legacy models are intentionally
// dropped, so Exposure is always empty.
func classifyUnified(label string) (kind, displayName, side, exposure string) {
	class, ok := unifiedClassIndex[label]
	if !ok {
		return label, humanizeLabel(label), "unknown", ""
	}
	return class.Label, class.DisplayName, "unknown", ""
}

// unifyTeacherDetections maps legacy teacher detections onto the sixteen
// classes, drops unmapped labels and deduplicates merged sources with a
// per-class NMS.
func unifyTeacherDetections(detections []Detection, width, height int, iouThreshold float64, maxDet int) []Detection {
	candidates := make([]yoloCandidate, 0, len(detections))
	for _, detection := range detections {
		classID, ok := teacherUnifiedClassID(detection.Detector, detection.Label)
		if !ok {
			continue
		}
		rect := denormalizeRect(detection.BBox, width, height)
		if !validRect(rect) {
			continue
		}
		candidates = append(candidates, yoloCandidate{
			rect:    rect,
			score:   detection.Confidence,
			classID: classID,
		})
	}
	kept := nonMaximumSuppressionPerClass(candidates, iouThreshold, maxDet)
	result := make([]Detection, 0, len(kept))
	for _, candidate := range kept {
		class := unifiedClasses[candidate.classID]
		result = append(result, Detection{
			Detector:     "teacher16",
			Model:        "teacher16",
			Label:        class.Label,
			Kind:         class.Label,
			DisplayName:  class.DisplayName,
			Side:         "unknown",
			SubjectIndex: -1,
			Confidence:   candidate.score,
			BBox:         normalizeRect(candidate.rect, width, height),
		})
	}
	return result
}

// nonMaximumSuppressionPerClass applies NMS independently per class so that
// overlapping regions of different anatomies (face/head, person/halfbody,
// bust/nipple, ...) never suppress each other. The result is globally ordered
// by score and capped to maxDet.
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
