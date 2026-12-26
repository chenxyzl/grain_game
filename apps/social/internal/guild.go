package social

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/chenxyzl/gsgen/gsmodel"
	"go.mongodb.org/mongo-driver/mongo"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/wordfilter"
	model "grain_game/apps/social/internal/social_model"
)

// GuildState 是 GuildActor 独占的无锁公会聚合状态，直接以单一 gsgen *model.GuildDoc
// 作为权威内存源并经 MongoDB 增量落盘，不携带好友或队伍状态。
type GuildState struct {
	guildID        string
	doc            *model.GuildDoc
	onlineGate     map[identity.CharacterID]string
	store          SocialStore
	deliver        DeliverFunc
	directPushMode bool
	seq            uint64
	now            func() time.Time
}

func NewGuildState(guildID string, deliver DeliverFunc, now func() time.Time) *GuildState {
	return &GuildState{
		guildID:    strings.TrimSpace(guildID),
		onlineGate: make(map[identity.CharacterID]string),
		deliver:    deliver,
		now:        defaultClock(now),
	}
}

func (g *GuildState) EnableDirectPushMode() {
	g.directPushMode = true
}

func (g *GuildState) BindOnline(charID identity.CharacterID, gateID string) {
	g.onlineGate[charID] = gateID
}

func (g *GuildState) UnbindOnline(charID identity.CharacterID) {
	delete(g.onlineGate, charID)
}

// AttachStore hydrates only this GuildActor's single GuildDoc from persistent storage.
func (g *GuildState) AttachStore(ctx context.Context, store SocialStore) error {
	g.store = store
	if store == nil || g.guildID == "" {
		return nil
	}
	doc, err := store.LoadGuildByID(ctx, g.guildID)
	if err != nil {
		return err
	}
	if doc != nil {
		g.doc = doc
	}
	return nil
}

func (g *GuildState) Flush(ctx context.Context) error {
	if g.store == nil || g.doc == nil || !g.doc.IsDirty() {
		return nil
	}
	return g.store.SaveGuildDirty(ctx, g.doc)
}

func (g *GuildState) persistDirty() {
	if g.store == nil || g.doc == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeOpTimeout)
	defer cancel()
	_ = g.store.SaveGuildDirty(ctx, g.doc)
}

func validateGuildName(raw string) (string, string, error) {
	name := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(name)
	if n < minGuildNameRunes || n > maxGuildNameRunes {
		return "", "", errcode.ErrGuildNameInvalid
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", "", errcode.ErrGuildNameInvalid
		}
	}
	if wordfilter.Default().Contains(name) {
		return "", "", errcode.ErrGuildNameSensitive
	}
	return name, wordfilter.NormalizeName(name), nil
}

func guildMemberRole(doc *model.GuildDoc, id identity.CharacterID) GuildRole {
	if doc == nil || doc.GetMembers() == nil {
		return 0
	}
	return GuildRole(doc.GetMembers().Get(int64(id)))
}

func (g *GuildState) Create(founder identity.CharacterID, rawName string) (string, error) {
	if g.doc != nil {
		return "", ErrAlreadyInGuild
	}
	name, normName, err := validateGuildName(rawName)
	if err != nil {
		return "", err
	}
	id := g.guildID
	if id == "" {
		g.seq++
		id = fmt.Sprintf("guild_%d", g.seq)
		g.guildID = id
	}
	gDoc := new(model.GuildDoc)
	gDoc.SetId(id)
	gDoc.SetName(name)
	gDoc.SetNameLower(normName)
	dm := gsmodel.NewDMap[int64, uint8]()
	dm.Set(int64(founder), uint8(RoleLeader))
	gDoc.SetMembers(dm)
	if g.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), storeOpTimeout)
		insErr := g.store.InsertGuild(ctx, gDoc)
		cancel()
		if insErr != nil {
			if mongo.IsDuplicateKeyError(insErr) {
				return "", errcode.ErrGuildNameTaken.WithParams(name)
			}
			return "", insErr
		}
	}
	g.doc = gDoc
	return id, nil
}

func (g *GuildState) Join(guildID string, member identity.CharacterID) error {
	if g.doc == nil || (guildID != "" && g.doc.GetId() != guildID) {
		return ErrNotFound
	}
	dm := g.doc.GetMembers()
	if dm == nil {
		dm = gsmodel.NewDMap[int64, uint8]()
		g.doc.SetMembers(dm)
	}
	if GuildRole(dm.Get(int64(member))) != 0 {
		return ErrAlreadyInGuild
	}
	dm.Set(int64(member), uint8(RoleMember))
	g.persistDirty()
	return nil
}

func (g *GuildState) SetRole(actor, target identity.CharacterID, newRole GuildRole) error {
	if g.doc == nil {
		return ErrNotInGuild
	}
	if guildMemberRole(g.doc, actor) == 0 || guildMemberRole(g.doc, target) == 0 {
		return ErrNotInGuild
	}
	if guildMemberRole(g.doc, actor) != RoleLeader || actor == target || newRole >= RoleLeader || newRole < RoleMember {
		return ErrPermissionDenied
	}
	g.doc.GetMembers().Set(int64(target), uint8(newRole))
	g.persistDirty()
	return nil
}

func (g *GuildState) Kick(actor, target identity.CharacterID) error {
	if g.doc == nil {
		return ErrNotInGuild
	}
	actorRole := guildMemberRole(g.doc, actor)
	targetRole := guildMemberRole(g.doc, target)
	if actorRole == 0 || targetRole == 0 {
		return ErrNotInGuild
	}
	if actorRole < RoleOfficer || actorRole <= targetRole {
		return ErrPermissionDenied
	}
	g.doc.GetMembers().Remove(int64(target))
	g.persistDirty()
	return nil
}

func (g *GuildState) SendGuildChat(from identity.CharacterID, text string) error {
	if g.doc == nil || guildMemberRole(g.doc, from) == 0 {
		return ErrNotInGuild
	}
	msg := ChatMessage{
		Channel: ChannelGuild,
		From:    from,
		GroupID: g.doc.GetId(),
		Text:    wordfilter.Default().Mask(text),
		SentAt:  g.now(),
	}
	if g.deliver != nil && g.doc.GetMembers() != nil {
		g.doc.GetMembers().Range(func(cid int64, _ uint8) bool {
			if gID, online := g.onlineGate[identity.CharacterID(cid)]; online || g.directPushMode {
				g.deliver(gID, identity.CharacterID(cid), msg)
			}
			return true
		})
	}
	return nil
}
