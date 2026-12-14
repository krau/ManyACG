package vision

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

func unifiedLabels() []string {
	labels := make([]string, len(unifiedClasses))
	for _, class := range unifiedClasses {
		labels[class.ID] = class.Label
	}
	return labels
}

func classifyManyACG(label string) (kind, displayName, side, exposure string) {
	class, ok := unifiedClassIndex[label]
	if !ok {
		return label, label, "unknown", ""
	}
	return class.Label, class.DisplayName, "unknown", ""
}
