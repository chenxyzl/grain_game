package world

import "fmt"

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
