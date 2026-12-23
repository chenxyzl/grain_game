package mail

import (
	"time"

	"grain_game/apps/game/internal/iface"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

var _ iface.IMails = (*Mails)(nil)

// Mails is a PlayerActor module (lock-free; relies on OnInit lifecycle guarantee without redundant ensureInit).
type Mails struct {
	iface.BasePlayerModule
	nextID   uint64
	mails    map[uint64]*ret.GetMails_Mail
	sendHits []time.Time
}

func (m *Mails) OnInit() {
	m.mails = make(map[uint64]*ret.GetMails_Mail)
}

func (m *Mails) CheckSendRate(now time.Time, max int, window time.Duration) bool {
	if max <= 0 || window <= 0 {
		return true
	}
	cutoff := now.Add(-window)
	kept := m.sendHits[:0]
	for _, ts := range m.sendHits {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= max {
		m.sendHits = kept
		return false
	}
	m.sendHits = append(kept, now)
	return true
}

func (m *Mails) SendMail(template *pbi.MailTemplate) {
	if template == nil {
		return
	}
	m.nextID++
	id := m.nextID
	rewards := make([]*ret.Item, 0, len(template.Rewards))
	for _, r := range template.Rewards {
		rewards = append(rewards, &ret.Item{Tid: r.Tid, Num: r.Num})
	}
	m.mails[id] = &ret.GetMails_Mail{
		Uid:        id,
		Tid:        template.Tid,
		FromUid:    template.FromUid,
		FromName:   template.FromName,
		Title:      template.Title,
		Content:    template.Content,
		Rewards:    rewards,
		Params:     template.Params,
		CreateTime: time.Now().UTC().Unix(),
	}
}

func (m *Mails) ReadMail(mailId uint64) ret.Code {
	mail, ok := m.mails[mailId]
	if !ok || mail.DeletedTime {
		return ret.Code_isNil
	}
	mail.ReadTime = true
	return ret.Code_ok
}

func (m *Mails) DeleteMail(mailId uint64) ret.Code {
	mail, ok := m.mails[mailId]
	if !ok || mail.DeletedTime {
		return ret.Code_isNil
	}
	if len(mail.Rewards) > 0 && !mail.GetTime {
		return ret.Code_isFalse
	}
	mail.DeletedTime = true
	return ret.Code_ok
}

func (m *Mails) GetMailReward(mailId uint64) ret.Code {
	mail, ok := m.mails[mailId]
	if !ok || mail.DeletedTime || len(mail.Rewards) == 0 || mail.GetTime {
		return ret.Code_isFalse
	}
	mail.GetTime = true
	mail.ReadTime = true
	return ret.Code_ok
}

func (m *Mails) GetMails(mailIds []uint64) []*ret.GetMails_Mail {
	out := make([]*ret.GetMails_Mail, 0, len(mailIds))
	for _, id := range mailIds {
		if mail, ok := m.mails[id]; ok && !mail.DeletedTime {
			out = append(out, mail)
		}
	}
	return out
}
