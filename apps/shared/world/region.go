package world

import "fmt"

const (
	regionKeyPrefix   = "r:"
	meshCellKeyPrefix = "m:"
	neighborGridSpan  = 1
)

// RegionName takes region indices, not centimetres.
func RegionName(k Point) string {
	return fmt.Sprintf("world-1-%d-%d", k.X, k.Y)
}

func ParseRegionName(name string) (Point, error) {
	var k Point
	if _, err := fmt.Sscanf(name, "world-1-%d-%d", &k.X, &k.Y); err != nil || RegionName(k) != name {
		return Point{}, fmt.Errorf("invalid region name %q", name)
	}
	return k, nil
}

// CanonicalRegionKey formats a fixed 256m Region coordinate into a canonical interest/cache key.
func CanonicalRegionKey(k Point) string {
	return fmt.Sprintf("%s%d:%d", regionKeyPrefix, k.X, k.Y)
}

// CanonicalMeshCellKey formats a Dynamic Server Meshing cell ID into a canonical interest/cache key.
func CanonicalMeshCellKey(cellID string) string {
	return meshCellKeyPrefix + cellID
}

// NeighborRegionKeys returns the 3x3 Region interest keys centered at regionCoord.
func NeighborRegionKeys(center Point) []string {
	keys := make([]string, 0, (2*neighborGridSpan+1)*(2*neighborGridSpan+1))
	for dx := -neighborGridSpan; dx <= neighborGridSpan; dx++ {
		for dy := -neighborGridSpan; dy <= neighborGridSpan; dy++ {
			keys = append(keys, CanonicalRegionKey(Point{X: center.X + int32(dx), Y: center.Y + int32(dy)}))
		}
	}
	return keys
}
