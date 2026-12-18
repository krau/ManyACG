package orb

import "testing"

func TestDistributeOctTreeSingleQuadrantAndOffset(t *testing.T) {
	// All keypoints clustered in the bottom-right quadrant with non-zero minX/minY offset (like detectLevel).
	var kps []keyPoint
	for y := 80; y < 96; y += 2 {
		for x := 80; x < 96; x += 2 {
			kps = append(kps, keyPoint{x: float32(x), y: float32(y), response: float32(x + y)})
		}
	}
	got := distributeOctTree(kps, 16, 100, 16, 100, 16)
	if len(got) < 12 {
		t.Fatalf("expected octree to subdivide single-quadrant cluster to ~16 keypoints, got %d", len(got))
	}
}
