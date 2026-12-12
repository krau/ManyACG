package vision

import "strings"

func classify(detector, label string) (kind, displayName, side, exposure string) {
	side = "unknown"
	kind = label
	displayName = humanizeLabel(label)

	switch detector {
	case "head":
		return "head", "Head", side, ""
	case "eye":
		return "eye", "Eye", side, ""
	case "face":
		return "face", "Face", side, ""
	case "hand":
		return "hand", "Hand", side, ""
	case "halfbody":
		return "halfbody", "Upper Body", side, ""
	case "person":
		return "person", "Person", side, ""
	case "censor":
		return "censor", censorDisplayName(label), side, ""
	case "nudenet":
		kind = nudeNetKind(label)
		if strings.HasSuffix(label, "_EXPOSED") {
			exposure = "exposed"
		} else if strings.HasSuffix(label, "_COVERED") {
			exposure = "covered"
		}
		return kind, humanizeLabel(label), side, exposure
	case "booru":
		return booruKind(label), booruDisplayName(label), side, ""
	default:
		return kind, displayName, side, ""
	}
}

func censorDisplayName(label string) string {
	switch label {
	case "nipple_f":
		return "Female Nipple"
	case "pussy":
		return "Female Genitalia"
	default:
		return humanizeLabel(label)
	}
}

func booruDisplayName(label string) string {
	if value, ok := booruDisplayNames[label]; ok {
		return value
	}
	return humanizeLabel(label)
}

var booruDisplayNames = map[string]string{
	"head":   "Head",
	"bust":   "Bust",
	"boob":   "Exposed Breasts",
	"shld":   "Shoulder",
	"sideb":  "Side Breast",
	"belly":  "Belly",
	"nopan":  "Exposed Pelvis",
	"butt":   "Buttocks",
	"ass":    "Exposed Buttocks",
	"split":  "Split Pose",
	"sprd":   "Exposed Split Pose",
	"vsplt":  "Standing Split Pose",
	"vsprd":  "Exposed Standing Split Pose",
	"hip":    "Hips",
	"wing":   "Wing",
	"feral":  "Feral Torso",
	"hdrago": "Dragon Head",
	"hpony":  "Pony Head",
	"hfox":   "Fox Head",
	"hrabb":  "Rabbit Head",
	"hcat":   "Cat Head",
	"hbear":  "Bear Head",
	"jacko":  "Jack-O Pose Front",
	"jackx":  "Jack-O Pose Rear",
	"hhorse": "Horse Head",
	"hbird":  "Bird Head",
}

func nudeNetKind(label string) string {
	switch {
	case strings.HasPrefix(label, "FEET_"):
		return "feet"
	case strings.HasPrefix(label, "ARMPITS_"):
		return "armpits"
	case strings.HasPrefix(label, "FACE_"):
		return "face"
	case strings.HasPrefix(label, "BELLY_"):
		return "belly"
	case strings.HasPrefix(label, "BUTTOCKS_"):
		return "buttocks"
	case strings.HasPrefix(label, "FEMALE_BREAST_"), strings.HasPrefix(label, "MALE_BREAST_"):
		return "breast"
	case strings.HasPrefix(label, "FEMALE_GENITALIA_"), strings.HasPrefix(label, "MALE_GENITALIA_"):
		return "genitalia"
	case strings.HasPrefix(label, "ANUS_"):
		return "anus"
	default:
		return strings.ToLower(label)
	}
}

func booruKind(label string) string {
	switch label {
	case "head", "hdrago", "hpony", "hfox", "hrabb", "hcat", "hbear", "hhorse", "hbird":
		return "head"
	case "bust", "boob", "shld", "sideb":
		return "torso"
	case "belly":
		return "belly"
	case "butt", "ass", "hip":
		return "buttocks"
	case "nopan":
		return "genitalia"
	case "split", "sprd", "vsplt", "vsprd", "jacko", "jackx":
		return "pose"
	case "wing":
		return "wing"
	case "feral":
		return "feral"
	default:
		return "booru_region"
	}
}

func humanizeLabel(label string) string {
	label = strings.ReplaceAll(label, "_", " ")
	words := strings.Fields(strings.ToLower(label))
	for i, word := range words {
		if word == "" {
			continue
		}
		words[i] = strings.ToUpper(word[:1]) + word[1:]
	}
	return strings.Join(words, " ")
}
