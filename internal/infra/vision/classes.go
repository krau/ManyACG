package vision

type UnifiedClass struct {
	ID          uint8
	Label       string
	DisplayName string
}

var unifiedClasses = [...]UnifiedClass{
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

var unifiedClassIndex = func() map[string]UnifiedClass {
	index := make(map[string]UnifiedClass, len(unifiedClasses))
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

// ClassMeta returns the label and display name for a unified class ID.
func ClassMeta(id uint8) (label, displayName string) {
	if int(id) < len(unifiedClasses) {
		c := unifiedClasses[id]
		return c.Label, c.DisplayName
	}
	return "unknown", "Unknown"
}
