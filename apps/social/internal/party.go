package social

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/wordfilter"
)

// PartyState 是 PartyActor 独占的纯内存无锁队伍与队聊聚合状态，不携带好友、公会或 DB 存储。
type PartyState struct {
	partyID        string
	party          *Party
	onlineGate     map[identity.CharacterID]string
	deliver        DeliverFunc
	directPushMode bool
	seq            uint64
	now            func() time.Time
}

func NewPartyState(partyID string, deliver DeliverFunc, now func() time.Time) *PartyState {
	return &PartyState{
		partyID:    strings.TrimSpace(partyID),
		onlineGate: make(map[identity.CharacterID]string),
		deliver:    deliver,
		now:        defaultClock(now),
	}
}

func (p *PartyState) EnableDirectPushMode() {
	p.directPushMode = true
}

func (p *PartyState) BindOnline(charID identity.CharacterID, gateID string) {
	p.onlineGate[charID] = gateID
}

func (p *PartyState) UnbindOnline(charID identity.CharacterID) {
	delete(p.onlineGate, charID)
}

func (p *PartyState) Create(leader identity.CharacterID) (string, error) {
	if p.party != nil {
		return "", ErrAlreadyInParty
	}
	id := p.partyID
	if id == "" {
		p.seq++
		id = fmt.Sprintf("party_%d", p.seq)
		p.partyID = id
	}
	p.party = &Party{
		ID:      id,
		Leader:  leader,
		Members: map[identity.CharacterID]bool{leader: true},
	}
	return id, nil
}

func (p *PartyState) Join(partyID string, member identity.CharacterID) error {
	if p.party == nil || (partyID != "" && p.party.ID != partyID) {
		return ErrNotFound
	}
	if p.party.Members[member] {
		return ErrAlreadyInParty
	}
	p.party.Members[member] = true
	return nil
}

func (p *PartyState) Leave(member identity.CharacterID) error {
	if p.party == nil || !p.party.Members[member] {
		return ErrNotInParty
	}
	delete(p.party.Members, member)
	if len(p.party.Members) == 0 {
		p.party = nil
		return nil
	}
	if p.party.Leader == member {
		ids := make([]identity.CharacterID, 0, len(p.party.Members))
		for id := range p.party.Members {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		p.party.Leader = ids[0]
	}
	return nil
}

func (p *PartyState) Leader() (identity.CharacterID, bool) {
	if p.party == nil {
		return 0, false
	}
	return p.party.Leader, true
}

func (p *PartyState) SendPartyChat(from identity.CharacterID, text string) error {
	if p.party == nil || !p.party.Members[from] {
		return ErrNotInParty
	}
	msg := ChatMessage{
		Channel: ChannelParty,
		From:    from,
		GroupID: p.party.ID,
		Text:    wordfilter.Default().Mask(text),
		SentAt:  p.now(),
	}
	if p.deliver != nil {
		for cid := range p.party.Members {
			if g, online := p.onlineGate[cid]; online || p.directPushMode {
				p.deliver(g, cid, msg)
			}
		}
	}
	return nil
}
