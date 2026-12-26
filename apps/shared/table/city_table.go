package table

import (
	"fmt"
	"strings"
)

const (
	CityKindCapital   = "city"
	CityKindSatellite = "satellite"
)

type CityElem struct {
	id           uint32 `json:"id"`
	cityId       string `json:"cityId"`
	name         string `json:"name"`
	kind         string `json:"kind"`
	parentCityId string `json:"parentCityId"`
	centerX      int32  `json:"centerX"`
	centerY      int32  `json:"centerY"`
	halfW        int32  `json:"halfW"`
	halfH        int32  `json:"halfH"`
	capacity     uint32 `json:"capacity"`
	services     string `json:"services"`
}

type cityTable struct {
	rowLoader[uint32, *CityElem] `in:"-"`
}

func (x *cityTable) afterLoad() error {
	seen := make(map[string]struct{})
	var firstErr error
	x.Range(func(k uint32, v *CityElem) bool {
		cid := strings.TrimSpace(v.GetCityId())
		if cid == "" || strings.TrimSpace(v.GetName()) == "" {
			firstErr = fmt.Errorf("city row %d missing cityId or name", k)
			return false
		}
		if _, dup := seen[cid]; dup {
			firstErr = fmt.Errorf("duplicate cityId %q in city table", cid)
			return false
		}
		seen[cid] = struct{}{}
		kind := strings.TrimSpace(v.GetKind())
		if kind != CityKindCapital && kind != CityKindSatellite {
			firstErr = fmt.Errorf("city %q has invalid kind %q", cid, kind)
			return false
		}
		if v.GetHalfW() <= 0 || v.GetHalfH() <= 0 || v.GetCapacity() == 0 {
			firstErr = fmt.Errorf("city %q has invalid bounds or capacity", cid)
			return false
		}
		return true
	})
	if firstErr != nil {
		return firstErr
	}
	// Cross-row referential integrity: every satellite must reference an existing capital city.
	capitals := make(map[string]struct{})
	x.Range(func(_ uint32, v *CityElem) bool {
		if strings.TrimSpace(v.GetKind()) == CityKindCapital {
			capitals[strings.TrimSpace(v.GetCityId())] = struct{}{}
		}
		return true
	})
	x.Range(func(_ uint32, v *CityElem) bool {
		if strings.TrimSpace(v.GetKind()) == CityKindSatellite {
			parent := strings.TrimSpace(v.GetParentCityId())
			if _, ok := capitals[parent]; !ok {
				firstErr = fmt.Errorf("satellite %q references unknown parentCityId %q", v.GetCityId(), parent)
				return false
			}
		}
		return true
	})
	return firstErr
}

func (x *cityTable) check(_ *Table) error { return nil }
