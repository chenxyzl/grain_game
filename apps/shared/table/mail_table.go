package table

import (
	"fmt"
	"strings"
)

const defaultMailSenderName = "System"

type MailElem struct {
	id      uint64 `json:"id"`
	name    string `json:"name"`
	sender  string `json:"sender"`
	title   string `json:"title"`
	content string `json:"content"`
	gold    int64  `json:"gold"`
	gems    int64  `json:"gems"`
	dropId  int32  `json:"dropId"`
	ttlDays int32  `json:"ttlDays"`
}

type mailTable struct {
	rowLoader[uint64, *MailElem] `in:"-"`
}

func (x *mailTable) afterLoad() error {
	var firstErr error
	x.Range(func(k uint64, v *MailElem) bool {
		if strings.TrimSpace(v.GetTitle()) == "" {
			firstErr = fmt.Errorf("mail template %d has empty title", k)
			return false
		}
		if strings.TrimSpace(v.GetSender()) == "" {
			v.setSender(defaultMailSenderName)
		}
		if v.GetGold() < 0 || v.GetGems() < 0 {
			firstErr = fmt.Errorf("mail template %d has negative currency gold=%d gems=%d", k, v.GetGold(), v.GetGems())
			return false
		}
		if v.GetTtlDays() < 0 {
			firstErr = fmt.Errorf("mail template %d has negative ttlDays=%d", k, v.GetTtlDays())
			return false
		}
		return true
	})
	return firstErr
}

func (x *mailTable) check(root *Table) error {
	var firstErr error
	x.Range(func(k uint64, v *MailElem) bool {
		if dropID := v.GetDropId(); dropID > 0 {
			if root.DropTable == nil || root.DropTable.GetById(dropID) == nil {
				firstErr = fmt.Errorf("mail template %d references missing dropId=%d", k, dropID)
				return false
			}
		}
		return true
	})
	return firstErr
}
