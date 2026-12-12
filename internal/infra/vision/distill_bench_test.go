package vision

// Temporary benchmark: compares the legacy 9-detector pipeline against the
// distilled YOLO26m ONNX exports. Runs only with DISTILL_BENCH=1.
//
//	DISTILL_BENCH=1 DISTILL_BENCH_IMAGES=/tmp/distill-bench-images.txt \
//	go test -run TestDistillBench -v ./internal/infra/vision

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	ort "github.com/getcharzp/onnxruntime_purego"
	_ "golang.org/x/image/webp"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
)

var distillLabels = []string{
	"person", "head", "face", "eye", "hand", "halfbody", "bust", "shoulder",
	"breast_exposed", "breast_covered", "nipple_female", "belly", "pelvis_exposed",
	"female_genitalia", "male_genitalia", "buttocks_exposed", "buttocks_covered",
	"hip", "armpits_exposed", "feet_exposed", "feet_covered", "wing", "cat_head",
	"rabbit_head",
}

// oldLabelToNew is the canonical teacher map from curation-rules.v1.json:
// exactly one source per distilled class. Other legacy labels have no
// counterpart in the 24-class model and are excluded from coverage.
var oldLabelToNew = map[string]int{
	"person/person": 0, "head/head": 1, "face/face": 2, "eye/eye": 3,
	"hand/hand": 4, "halfbody/halfbody": 5,
	"booru/bust": 6, "booru/shld": 7,
	"nudenet/FEMALE_BREAST_EXPOSED": 8, "nudenet/FEMALE_BREAST_COVERED": 9,
	"censor/nipple_f": 10, "booru/belly": 11, "booru/nopan": 12,
	"censor/pussy": 13, "censor/penis": 14,
	"booru/ass": 15, "booru/butt": 16, "booru/hip": 17,
	"nudenet/ARMPITS_EXPOSED": 18,
	"nudenet/FEET_EXPOSED":    19, "nudenet/FEET_COVERED": 20,
	"booru/wing": 21, "booru/hcat": 22, "booru/hrabb": 23,
}

type benchCand struct {
	classID int
	score   float64
	rect    Rect // original-image pixels
	tag     string
}

type benchImage struct {
	name string
	img  image.Image
	w, h int
}

type dumpedDet struct {
	Class int        `json:"class"`
	Score float64    `json:"score"`
	Box   [4]float64 `json:"box"`
}

type dumpedImage struct {
	Name   string      `json:"name"`
	Width  int         `json:"width"`
	Height int         `json:"height"`
	Raw25  []dumpedDet `json:"raw25"`
	E2E    []dumpedDet `json:"e2e"`
}

type clsAgg struct {
	base, raw25, raw50, e2e          int
	matched25, matched50, e2eMatched int
}

func TestDistillBench(t *testing.T) {
	if os.Getenv("DISTILL_BENCH") == "" {
		t.Skip("set DISTILL_BENCH=1 to run the distillation comparison")
	}
	runtimePath := envOr("DISTILL_BENCH_RUNTIME", "../../../dist/manyacg-vision-cloud/onnxruntime-cuda/lib/libonnxruntime.so")
	modelDir := envOr("DISTILL_BENCH_MODEL_DIR", "../../../data/vision-distill/models")
	newDir := envOr("DISTILL_BENCH_NEW_DIR", "../../../data/vision-distill/yolo26m-v3")
	listPath := envOr("DISTILL_BENCH_IMAGES", "/tmp/distill-bench-images.txt")
	threads := atoiOr("DISTILL_BENCH_THREADS", 4)

	images := loadBenchImages(t, listPath)
	ctx := context.Background()

	base, err := Init(ctx, runtimecfg.VisionConfig{
		Enable:            true,
		RuntimePath:       runtimePath,
		ExecutionProvider: "cpu",
		ModelDir:          modelDir,
		Workers:           1,
		RescanInterval:    600,
		TimeoutSeconds:    120,
		MaxAttempts:       5,
		MaxSourcePixels:   50_000_000,
		IntraOpThreads:    threads,
		EnqueueBatchSize:  1,
	})
	if err != nil {
		t.Fatalf("init legacy pipeline: %v", err)
	}
	defer base.Close()

	man, ok := base.(*manager)
	if !ok {
		t.Fatal("legacy engine is not *manager")
	}
	eng := man.engine
	sessionCfg := detectorSessionConfig{intraOpThreads: threads}
	spec := modelSpec{
		Detector: "distill", Name: "yolo26m_v3", InputSize: 640,
		Labels: distillLabels, Threshold: 0.25, IoUThreshold: 0.7, Kind: modelKindYOLO,
	}
	rawDet, err := newYOLODetector(eng, spec, newDir+"/best.onnx", sessionCfg)
	if err != nil {
		t.Fatalf("load best.onnx: %v", err)
	}
	defer rawDet.Close()
	e2eDet, err := newYOLODetector(eng, spec, newDir+"/best_e2e.onnx", sessionCfg)
	if err != nil {
		t.Fatalf("load best_e2e.onnx: %v", err)
	}
	defer e2eDet.Close()
	t.Logf("ORT %s | processors=%d | legacy detectors=%v", eng.GetVersion(), threads, man.LoadedDetectors())

	agg := make([]*clsAgg, len(distillLabels))
	for i := range agg {
		agg[i] = &clsAgg{}
	}

	var totalBaseMS, totalRawMS, totalE2EMS float64
	var rawE2EMatch, rawE2ETotal int
	var rawE2EIoUSum float64
	var firstBase, firstRaw25 []benchCand
	var ignored int
	dumpPath := os.Getenv("DISTILL_BENCH_DUMP")
	var dumped []dumpedImage
	var miss struct {
		total, lowScore, classMismatch, noOverlap int
		examples                                  []string
	}

	for idx, bi := range images {
		run := func() ([]Detection, []benchCand, []benchCand, []benchCand, []benchCand, time.Duration, time.Duration, time.Duration) {
			start := time.Now()
			dets, err := base.Analyze(ctx, bi.img)
			baseDur := time.Since(start)
			if err != nil {
				t.Fatalf("legacy analyze: %v", err)
			}

			data, scale, padX, padY := letterboxNCHW(bi.img, 640)
			input, err := ort.NewTensor([]int64{1, 3, 640, 640}, data)
			if err != nil {
				t.Fatalf("tensor: %v", err)
			}
			defer input.Close()

			mapX := func(v float64) float64 { return (v - float64(padX)) / scale }
			mapY := func(v float64) float64 { return (v - float64(padY)) / scale }

			start = time.Now()
			shape, values, err := rawDet.runAndRead(input)
			if err != nil {
				t.Fatalf("best.onnx run: %v", err)
			}
			raw25 := nmsPerClass(decodeRawCandidates(values, shape, len(distillLabels), 0.25, mapX, mapY, bi.w, bi.h), 0.7)
			raw50 := nmsPerClass(decodeRawCandidates(values, shape, len(distillLabels), 0.50, mapX, mapY, bi.w, bi.h), 0.7)
			rawLow := decodeRawCandidates(values, shape, len(distillLabels), 0.05, mapX, mapY, bi.w, bi.h)
			rawDur := time.Since(start)

			start = time.Now()
			shape, values, err = e2eDet.runAndRead(input)
			if err != nil {
				t.Fatalf("best_e2e.onnx run: %v", err)
			}
			e2e := decodeE2ECandidates(values, shape, 0.25, mapX, mapY, bi.w, bi.h)
			e2eDur := time.Since(start)
			return dets, raw25, raw50, e2e, rawLow, baseDur, rawDur, e2eDur
		}

		dets, raw25, raw50, e2e, rawLow, baseDur, rawDur, e2eDur := run()
		if idx == 0 { // warm up, then measure image 0 again
			dets, raw25, raw50, e2e, rawLow, baseDur, rawDur, e2eDur = run()
		}
		baseCands := legacyCandidates(dets, bi.w, bi.h)
		ignored += len(dets) - len(baseCands)
		if idx == 0 {
			firstBase, firstRaw25 = baseCands, raw25
		}
		m25 := matchDetailed(baseCands, raw25, 0.5)
		matched25 := m25.matched
		matched50, _ := matchCandidates(baseCands, raw50, 0.5)
		e2eMatched, _ := matchCandidates(baseCands, e2e, 0.5)
		rawVsE2E, iouSum := matchCandidates(e2e, raw25, 0.9)

		totalBaseMS += ms(baseDur)
		totalRawMS += ms(rawDur)
		totalE2EMS += ms(e2eDur)
		rawE2EMatch += rawVsE2E
		rawE2ETotal += len(e2e)
		rawE2EIoUSum += iouSum

		accumulate(agg, baseCands, raw25, raw50, e2e)
		if dumpPath != "" {
			dumped = append(dumped, dumpedImage{Name: bi.name, Width: bi.w, Height: bi.h,
				Raw25: dumpCands(raw25), E2E: dumpCands(e2e)})
		}

		// Why did a legacy box have no same-class match?
		for i, b := range baseCands {
			if m25.usedBase[i] {
				continue
			}
			miss.total++
			bestIoU, bestIdx := 0.0, -1
			for j := range rawLow {
				if v := plainIoU(b.rect, rawLow[j].rect); v > bestIoU {
					bestIoU, bestIdx = v, j
				}
			}
			switch {
			case bestIdx < 0 || bestIoU < 0.3:
				miss.noOverlap++
				if len(miss.examples) < 20 {
					miss.examples = append(miss.examples, fmt.Sprintf("%s conf=%.2f -> no overlap", b.tag, b.score))
				}
			case rawLow[bestIdx].score < 0.25:
				miss.lowScore++
				if len(miss.examples) < 20 {
					miss.examples = append(miss.examples, fmt.Sprintf("%s conf=%.2f -> %s score=%.2f iou=%.2f (below 0.25)",
						b.tag, b.score, rawLow[bestIdx].tag, rawLow[bestIdx].score, bestIoU))
				}
			default:
				miss.classMismatch++
				if len(miss.examples) < 20 {
					miss.examples = append(miss.examples, fmt.Sprintf("%s conf=%.2f -> %s score=%.2f iou=%.2f (class differs)",
						b.tag, b.score, rawLow[bestIdx].tag, rawLow[bestIdx].score, bestIoU))
				}
			}
		}
		t.Logf("%-42s %4dx%-4d base=%3d raw25=%3d(m=%2d) raw50=%3d(m=%2d) e2e=%3d(m=%2d) e2e~raw=%2d/%2d | %5.1f / %5.1f / %5.1f ms",
			bi.name, bi.w, bi.h, len(baseCands), len(raw25), matched25, len(raw50), matched50,
			len(e2e), e2eMatched, rawVsE2E, len(e2e), ms(baseDur), ms(rawDur), ms(e2eDur))
	}

	if dumpPath != "" {
		blob, err := json.MarshalIndent(dumped, "", " ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dumpPath, blob, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("dumped %d images to %s", len(dumped), dumpPath)
	}

	n := float64(len(images))
	t.Logf("mean per image: legacy(all 9)=%.1fms  best.onnx=%.1fms  best_e2e=%.1fms", totalBaseMS/n, totalRawMS/n, totalE2EMS/n)

	var tb, tr25, tm25, tr50, tm50, te, tem int
	for _, a := range agg {
		tb += a.base
		tr25 += a.raw25
		tm25 += a.matched25
		tr50 += a.raw50
		tm50 += a.matched50
		te += a.e2e
		tem += a.e2eMatched
	}
	t.Logf("totals: legacy=%d | raw@0.25=%d match=%d(%.1f%%) | raw@0.50=%d match=%d(%.1f%%) | e2e=%d match=%d(%.1f%%)",
		tb, tr25, tm25, pct(tm25, tb), tr50, tm50, pct(tm50, tb), te, tem, pct(tem, tb))
	t.Logf("raw@0.25 vs e2e: %d/%d matched @IoU>=0.9, mean matched IoU=%.4f",
		rawE2EMatch, rawE2ETotal, safeDiv(rawE2EIoUSum, float64(rawE2EMatch)))

	t.Logf("legacy detections dropped as non-canonical: %d", ignored)
	t.Logf("unmatched legacy boxes: %d (below-threshold=%d, class-mismatch=%d, no-overlap=%d)",
		miss.total, miss.lowScore, miss.classMismatch, miss.noOverlap)
	for _, e := range miss.examples {
		t.Logf("  miss: %s", e)
	}
	t.Logf("%-18s %6s %7s %7s %7s %7s %6s", "class", "base", "raw25", "match25", "raw50", "match50", "e2e")
	for i, name := range distillLabels {
		a := agg[i]
		if a.base == 0 && a.raw25 == 0 && a.e2e == 0 {
			continue
		}
		t.Logf("%-18s %6d %7d %7d %7d %7d %6d", name, a.base, a.raw25, a.matched25, a.raw50, a.matched50, a.e2e)
	}

	// Preprocessing check: current production path stretches to a square.
	if len(images) > 0 {
		bi := images[0]
		input, err := prepareYOLOInput(bi.img, 640)
		if err != nil {
			t.Fatalf("stretch input: %v", err)
		}
		shape, values, err := rawDet.runAndRead(input)
		input.Close()
		if err != nil {
			t.Fatalf("raw stretch run: %v", err)
		}
		mapX := func(v float64) float64 { return v / 640 * float64(bi.w) }
		mapY := func(v float64) float64 { return v / 640 * float64(bi.h) }
		stretch := nmsPerClass(decodeRawCandidates(values, shape, len(distillLabels), 0.25, mapX, mapY, bi.w, bi.h), 0.7)
		matched, _ := matchCandidates(firstBase, stretch, 0.5)
		t.Logf("preprocess on image[0]: stretch=%d dets, coverage=%d/%d | letterbox=%d dets",
			len(stretch), matched, len(firstBase), len(firstRaw25))
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func atoiOr(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil && v > 0 {
		return v
	}
	return def
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func pct(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return 100 * float64(a) / float64(b)
}

func safeDiv(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return a / b
}

func loadBenchImages(t *testing.T, listPath string) []benchImage {
	t.Helper()
	raw, err := os.ReadFile(listPath)
	if err != nil {
		t.Fatalf("read image list: %v", err)
	}
	var out []benchImage
	for _, line := range strings.Split(string(raw), "\n") {
		path := strings.TrimSpace(line)
		if path == "" {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatalf("open %s: %v", path, err)
		}
		img, _, err := image.Decode(f)
		f.Close()
		if err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		b := img.Bounds()
		parts := strings.Split(path, "/")
		out = append(out, benchImage{name: parts[len(parts)-1], img: img, w: b.Dx(), h: b.Dy()})
	}
	if len(out) == 0 {
		t.Fatal("no images")
	}
	return out
}

// letterboxNCHW mimics Ultralytics' letterbox: aspect-preserving bilinear
// resize onto a size x size canvas filled with value 114.
func letterboxNCHW(img image.Image, size int) ([]float32, float64, int, int) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	scale := math.Min(float64(size)/float64(w), float64(size)/float64(h))
	nw := max(1, int(math.Round(float64(w)*scale)))
	nh := max(1, int(math.Round(float64(h)*scale)))
	canvas := image.NewRGBA(image.Rect(0, 0, size, size))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.RGBA{114, 114, 114, 255}), image.Point{}, draw.Src)
	scaled := resizeBilinear(img, nw, nh)
	padX := int(math.Round(float64(size-nw)/2 - 0.1))
	padY := int(math.Round(float64(size-nh)/2 - 0.1))
	draw.Draw(canvas, image.Rect(padX, padY, padX+nw, padY+nh), scaled, image.Point{}, draw.Src)
	return rgbaToNCHW01(canvas), scale, padX, padY
}

func decodeRawCandidates(values []float32, shape []int64, classCount int, threshold float64,
	mapX, mapY func(float64) float64, imgW, imgH int) []benchCand {
	if len(shape) != 3 || int(shape[1]) != 4+classCount || shape[2] <= 0 {
		return nil
	}
	boxes := int(shape[2])
	if len(values) < (4+classCount)*boxes {
		return nil
	}
	out := make([]benchCand, 0, 64)
	for i := range boxes {
		best := float64(values[4*boxes+i])
		classID := 0
		for c := 1; c < classCount; c++ {
			if s := float64(values[(4+c)*boxes+i]); s > best {
				best, classID = s, c
			}
		}
		if best < threshold {
			continue
		}
		cx, cy := float64(values[i]), float64(values[boxes+i])
		bw, bh := float64(values[2*boxes+i]), float64(values[3*boxes+i])
		rect := Rect{
			X1: mapX(cx - bw/2), Y1: mapY(cy - bh/2),
			X2: mapX(cx + bw/2), Y2: mapY(cy + bh/2),
		}
		rect = clipRect(rect, float64(imgW), float64(imgH))
		if !validRect(rect) {
			continue
		}
		out = append(out, benchCand{classID: classID, score: best, rect: rect, tag: distillLabels[classID]})
	}
	return out
}

func decodeE2ECandidates(values []float32, shape []int64, threshold float64,
	mapX, mapY func(float64) float64, imgW, imgH int) []benchCand {
	if len(shape) != 3 || shape[2] != 6 || shape[1] <= 0 {
		return nil
	}
	rows := int(shape[1])
	if len(values) < rows*6 {
		return nil
	}
	out := make([]benchCand, 0, 64)
	for i := range rows {
		off := i * 6
		score := float64(values[off+4])
		if score < threshold {
			continue
		}
		classID := int(values[off+5])
		if classID < 0 || classID >= len(distillLabels) {
			continue
		}
		rect := Rect{
			X1: mapX(float64(values[off])), Y1: mapY(float64(values[off+1])),
			X2: mapX(float64(values[off+2])), Y2: mapY(float64(values[off+3])),
		}
		rect = clipRect(rect, float64(imgW), float64(imgH))
		if !validRect(rect) {
			continue
		}
		out = append(out, benchCand{classID: classID, score: score, rect: rect})
	}
	return out
}

func legacyCandidates(dets []Detection, w, h int) []benchCand {
	out := make([]benchCand, 0, len(dets))
	for _, d := range dets {
		id, ok := oldLabelToNew[d.Detector+"/"+d.Label]
		if !ok || id < 0 {
			continue
		}
		out = append(out, benchCand{
			classID: id, score: d.Confidence,
			rect: Rect{X1: d.BBox.X1 * float64(w), Y1: d.BBox.Y1 * float64(h),
				X2: d.BBox.X2 * float64(w), Y2: d.BBox.Y2 * float64(h)},
			tag: d.Detector + "/" + d.Label,
		})
	}
	// Several legacy detectors emit the same semantic box (e.g. face vs
	// FACE_FEMALE); collapse duplicates within a class so coverage is not
	// double-counted.
	return nmsPerClass(out, 0.55)
}

func plainIoU(a, b Rect) float64 {
	inter := intersectionArea(a, b)
	union := rectArea(a) + rectArea(b) - inter
	if union <= 0 {
		return 0
	}
	return inter / union
}

func nmsPerClass(cands []benchCand, iouThreshold float64) []benchCand {
	byClass := make(map[int][]benchCand, 32)
	for _, c := range cands {
		byClass[c.classID] = append(byClass[c.classID], c)
	}
	out := make([]benchCand, 0, len(cands))
	for _, list := range byClass {
		sort.SliceStable(list, func(i, j int) bool { return list[i].score > list[j].score })
		kept := make([]benchCand, 0, len(list))
		for _, c := range list {
			dup := false
			for _, k := range kept {
				if plainIoU(c.rect, k.rect) > iouThreshold {
					dup = true
					break
				}
			}
			if !dup {
				kept = append(kept, c)
			}
		}
		out = append(out, kept...)
	}
	return out
}

type matchStats struct {
	matched  int
	iouSum   float64
	usedBase []bool
	usedTest []bool
}

// matchCandidates greedily matches base boxes to test boxes of the same class.
func matchCandidates(base, test []benchCand, iouThreshold float64) (int, float64) {
	m := matchDetailed(base, test, iouThreshold)
	return m.matched, m.iouSum
}

func matchDetailed(base, test []benchCand, iouThreshold float64) matchStats {
	sortedBase := append([]benchCand(nil), base...)
	sort.SliceStable(sortedBase, func(i, j int) bool { return sortedBase[i].score > sortedBase[j].score })
	used := make([]bool, len(test))
	usedBase := make([]bool, len(base))
	matched := 0
	iouSum := 0.0
	for _, b := range sortedBase {
		bestIdx, bestIoU := -1, iouThreshold
		for j, c := range test {
			if used[j] || c.classID != b.classID {
				continue
			}
			if v := plainIoU(b.rect, c.rect); v >= bestIoU {
				bestIoU, bestIdx = v, j
			}
		}
		if bestIdx >= 0 {
			used[bestIdx] = true
			for i := range base {
				if !usedBase[i] && base[i].classID == b.classID && base[i].rect == b.rect && base[i].score == b.score {
					usedBase[i] = true
					break
				}
			}
			matched++
			iouSum += bestIoU
		}
	}
	return matchStats{matched: matched, iouSum: iouSum, usedBase: usedBase, usedTest: used}
}

func accumulate(agg []*clsAgg, base, raw25, raw50, e2e []benchCand) {
	for id := range agg {
		baseSub, rawSub := filterClass(base, id), filterClass(raw25, id)
		a := agg[id]
		a.base += len(baseSub)
		a.raw25 += len(rawSub)
		a.raw50 += len(filterClass(raw50, id))
		a.e2e += len(filterClass(e2e, id))
		a.matched25 += mustMatch(baseSub, rawSub)
		a.matched50 += mustMatch(baseSub, filterClass(raw50, id))
		a.e2eMatched += mustMatch(baseSub, filterClass(e2e, id))
	}
}

func filterClass(cands []benchCand, id int) []benchCand {
	out := make([]benchCand, 0, 8)
	for _, c := range cands {
		if c.classID == id {
			out = append(out, c)
		}
	}
	return out
}

func dumpCands(cands []benchCand) []dumpedDet {
	out := make([]dumpedDet, 0, len(cands))
	for _, c := range cands {
		out = append(out, dumpedDet{Class: c.classID, Score: c.score,
			Box: [4]float64{c.rect.X1, c.rect.Y1, c.rect.X2, c.rect.Y2}})
	}
	return out
}

func mustMatch(base, test []benchCand) int {
	m, _ := matchCandidates(base, test, 0.5)
	return m
}
