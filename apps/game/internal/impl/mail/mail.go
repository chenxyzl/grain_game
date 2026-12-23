package mail

import (
	"sync"
	"sync/atomic"
	"time"

	"grain_game/apps/game/internal/iface"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

var _ iface.IMails = (*Mails)(nil)

type Mails struct {
	iface.BasePlayerModule
	mu     sync.RWMutex
	nextID atomic.Uint64
	mails  map[uint64]*ret.GetMails_Mail
}

func (m *Mails) OnInit() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mails == nil {
		m.mails = make(map[uint64]*ret.GetMails_Mail)
	}
}

func (m *Mails) ensureInitLocked() {
	if m.mails == nil {
		m.mails = make(map[uint64]*ret.GetMails_Mail)
	}
}

func (m *Mails) SendMail(template *pbi.MailTemplate) {
	if template == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureInitLocked()
	id := m.nextID.Add(1)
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
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureInitLocked()
	mail, ok := m.mails[mailId]
	if !ok || mail.DeletedTime {
		return ret.Code_isNil
	}
	mail.ReadTime = true
	return ret.Code_ok
}

func (m *Mails) DeleteMail(mailId uint64) ret.Code {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureInitLocked()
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
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureInitLocked()
	mail, ok := m.mails[mailId]
	if !ok || mail.DeletedTime || len(mail.Rewards) == 0 || mail.GetTime {
		return ret.Code_isFalse
	}
	mail.GetTime = true
	mail.ReadTime = true
	return ret.Code_ok
}

func (m *Mails) GetMails(mailIds []uint64) []*ret.GetMails_Mail {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.mails == nil {
		return nil
	}
	out := make([]*ret.GetMails_Mail, 0, len(mailIds))
	for _, id := range mailIds {
		if mail, ok := m.mails[id]; ok && !mail.DeletedTime {
			out = append(out, mail)
		}
	}
	return out
}
