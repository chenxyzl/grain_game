package world

import (
	"fmt"
	"strings"
)

const (
	DefaultSafeRectMinCm      int32 = -3200
	DefaultSafeRectMaxCm      int32 = 3200
	DefaultSafeRectCellStepCm int32 = 3200
)

// SafeZoneRect defines an axis-aligned half-open non-combat safe zone [MinX, MaxX) x [MinY, MaxY).
type SafeZoneRect struct {
	MinX, MinY int32
	MaxX, MaxY int32
}

// DefaultSafeZoneRect returns the canonical central sanctuary safe zone [-3200, 3200) cm.
func DefaultSafeZoneRect() SafeZoneRect {
	return SafeZoneRect{
		MinX: DefaultSafeRectMinCm,
		MinY: DefaultSafeRectMinCm,
		MaxX: DefaultSafeRectMaxCm,
		MaxY: DefaultSafeRectMaxCm,
	}
}

// Contains reports whether p lies within the half-open safe rectangle.
func (r SafeZoneRect) Contains(p Point) bool {
	return p.X >= r.MinX && p.Y >= r.MinY && p.X < r.MaxX && p.Y < r.MaxY
}

// ParseSafeZoneRect parses a cell-aligned "minX,minY,maxX,maxY" string (e.g. GRAIN_SAFE_RECT).
func ParseSafeZoneRect(raw string) (SafeZoneRect, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultSafeZoneRect(), nil
	}
	var r SafeZoneRect
	n, err := fmt.Sscanf(raw, "%d,%d,%d,%d", &r.MinX, &r.MinY, &r.MaxX, &r.MaxY)
	if err != nil || n != 4 || r.MinX >= r.MaxX || r.MinY >= r.MaxY ||
		r.MinX%DefaultSafeRectCellStepCm != 0 || r.MinY%DefaultSafeRectCellStepCm != 0 ||
		r.MaxX%DefaultSafeRectCellStepCm != 0 || r.MaxY%DefaultSafeRectCellStepCm != 0 {
		return SafeZoneRect{}, fmt.Errorf("safe rect %q requires cell-aligned bounds", raw)
	}
	return r, nil
}

// IsInSafeZone reports whether p lies inside the primary safe rect or any configured capital city zone.
func IsInSafeZone(p Point, rect SafeZoneRect, cities *CityCatalog) bool {
	if rect.Contains(p) {
		return true
	}
	if cities != nil && cities.IsInAnyCity(p) {
		return true
	}
	return false
}
