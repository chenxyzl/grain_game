package table

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/chenxyzl/gsgen/gsmodel"
)

const (
	dropEntrySep        = "&"
	dropFieldSep        = "|"
	dropEntryMinParts   = 2
	dropEntryBoundParts = 3
	boolTrueDigit       = "1"
	boolTrueText        = "true"
)

// DropEntry represents one parsed item reward inside a drop bundle ("tid|count|bound").
type DropEntry struct {
	templateId uint64 `json:"templateId"`
	count      int32  `json:"count"`
	bound      bool   `json:"bound"`
}

type DropElem struct {
	id          int32                     `json:"id"`
	name        string                    `json:"name"`
	des         string                    `json:"des"`
	gold        int64                     `json:"gold"`
	gems        int64                     `json:"gems"`
	itemsRaw    string                    `json:"items"`
	parsedItems *gsmodel.AList[*DropEntry] `json:"-"`
}

type dropTable struct {
	rowLoader[int32, *DropElem] `in:"-"`
}

func (x *dropTable) afterLoad() error {
	var firstErr error
	x.Range(func(k int32, v *DropElem) bool {
		raw := strings.TrimSpace(v.GetItemsRaw())
		list := gsmodel.NewAList[*DropEntry]()
		if raw != "" {
			for _, ch := range strings.Split(raw, dropEntrySep) {
				ch = strings.TrimSpace(ch)
				if ch == "" {
					continue
				}
				parts := strings.Split(ch, dropFieldSep)
				if len(parts) < dropEntryMinParts {
					firstErr = fmt.Errorf("drop %d invalid item entry %q (want tid|count[|bound])", k, ch)
					return false
				}
				tid, err := strconv.ParseUint(strings.TrimSpace(parts[0]), 10, 64)
				if err != nil || tid == 0 {
					firstErr = fmt.Errorf("drop %d invalid templateId in %q", k, ch)
					return false
				}
				cnt, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 32)
				if err != nil || cnt <= 0 {
					firstErr = fmt.Errorf("drop %d invalid count in %q", k, ch)
					return false
				}
				bound := false
				if len(parts) >= dropEntryBoundParts {
					b := strings.TrimSpace(parts[2])
					bound = b == boolTrueDigit || strings.EqualFold(b, boolTrueText)
				}
				entry := new(DropEntry)
				entry.setTemplateId(tid)
				entry.setCount(int32(cnt))
				entry.setBound(bound)
				list.Append(entry)
			}
		}
		v.setParsedItems(list)
		return true
	})
	return firstErr
}

func (x *dropTable) check(root *Table) error {
	var firstErr error
	x.Range(func(k int32, v *DropElem) bool {
		if list := v.GetParsedItems(); list != nil {
			list.Range(func(_ int, it *DropEntry) bool {
				if root.ItemTable == nil || root.ItemTable.GetById(it.GetTemplateId()) == nil {
					firstErr = fmt.Errorf("drop %d references missing item templateId=%d", k, it.GetTemplateId())
					return false
				}
				return true
			})
		}
		return firstErr == nil
	})
	return firstErr
}
