package social

import (
	"context"
	"time"

	"github.com/chenxyzl/gsgen/gsmodel"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/wordfilter"
	model "grain_game/apps/social/internal/social_model"
)

// FriendBook 是 FriendActor 独占的无锁好友与私聊领域状态，直接以 gsgen *model.FriendListDoc
// 作为唯一权威内存源，不携带队伍或公会状态。
type FriendBook struct {
	ownerID        identity.CharacterID
	friendDocs     map[identity.CharacterID]*model.FriendListDoc
	onlineGate     map[identity.CharacterID]string
	store          SocialStore
	deliver        DeliverFunc
	directPushMode bool
	now            func() time.Time
}

func NewFriendBook(ownerID identity.CharacterID, deliver DeliverFunc, now func() time.Time) *FriendBook {
	return &FriendBook{
		ownerID:    ownerID,
		friendDocs: make(map[identity.CharacterID]*model.FriendListDoc),
		onlineGate: make(map[identity.CharacterID]string),
		deliver:    deliver,
		now:        defaultClock(now),
	}
}

func (f *FriendBook) EnableDirectPushMode() {
	f.directPushMode = true
}

func (f *FriendBook) BindOnline(charID identity.CharacterID, gateID string) {
	f.onlineGate[charID] = gateID
}

func (f *FriendBook) UnbindOnline(charID identity.CharacterID) {
	delete(f.onlineGate, charID)
}

// AttachStore hydrates only this FriendActor's owner FriendListDoc from persistent storage.
func (f *FriendBook) AttachStore(ctx context.Context, store SocialStore) error {
	f.store = store
	if store == nil || f.ownerID <= 0 {
		return nil
	}
	doc, err := store.LoadFriendByID(ctx, int64(f.ownerID))
	if err != nil {
		return err
	}
	if doc != nil {
		f.friendDocs[f.ownerID] = doc
	}
	return nil
}

func (f *FriendBook) Flush(ctx context.Context) error {
	if f.store == nil {
		return nil
	}
	var firstErr error
	for _, doc := range f.friendDocs {
		if doc.IsDirty() {
			if err := f.store.SaveFriendListDirty(ctx, doc); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (f *FriendBook) mutateFriendDoc(owner, peer identity.CharacterID, add bool) {
	doc, exists := f.friendDocs[owner]
	if !exists && f.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), storeOpTimeout)
		loaded, err := f.store.LoadFriendByID(ctx, int64(owner))
		cancel()
		if err == nil && loaded != nil {
			doc = loaded
			exists = true
			f.friendDocs[owner] = doc
		}
	}
	isNew := !exists
	if isNew {
		if !add {
			return
		}
		doc = new(model.FriendListDoc)
		doc.SetId(int64(owner))
		dm := gsmodel.NewDMap[int64, bool]()
		dm.Set(int64(peer), true)
		doc.SetFriends(dm)
		f.friendDocs[owner] = doc
	} else {
		dm := doc.GetFriends()
		if dm == nil {
			if !add {
				return
			}
			dm = gsmodel.NewDMap[int64, bool]()
			doc.SetFriends(dm)
		}
		if add {
			dm.Set(int64(peer), true)
		} else {
			dm.Remove(int64(peer))
		}
	}
	if f.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeOpTimeout)
	defer cancel()
	if isNew {
		_ = f.store.InsertFriendList(ctx, doc)
		return
	}
	_ = f.store.SaveFriendListDirty(ctx, doc)
}

func (f *FriendBook) AddFriend(a, b identity.CharacterID) error {
	if a <= 0 || b <= 0 || a == b {
		return ErrPermissionDenied
	}
	f.mutateFriendDoc(a, b, true)
	f.mutateFriendDoc(b, a, true)
	return nil
}

func (f *FriendBook) RemoveFriend(a, b identity.CharacterID) {
	f.mutateFriendDoc(a, b, false)
	f.mutateFriendDoc(b, a, false)
}

func (f *FriendBook) AreFriends(a, b identity.CharacterID) bool {
	doc := f.friendDocs[a]
	if doc == nil || doc.GetFriends() == nil {
		return false
	}
	return doc.GetFriends().Get(int64(b))
}

func (f *FriendBook) SendPrivateChat(from, to identity.CharacterID, text string) error {
	gateID, online := f.onlineGate[to]
	if !online && !f.directPushMode {
		return ErrRecipientOffline
	}
	clean := wordfilter.Default().Mask(text)
	if f.deliver != nil {
		f.deliver(gateID, to, ChatMessage{
			Channel: ChannelPrivate,
			From:    from,
			To:      to,
			Text:    clean,
			SentAt:  f.now(),
		})
	}
	return nil
}
