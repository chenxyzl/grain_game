package internal

import (
	"testing"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/game/internal/impl/bag"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

// newBoundTestPlayer creates a standard Player with all 9 IPlayerModule implementations
// bound to an in-memory *model.Character. When starterInit is true, modules skip starter grants.
func newBoundTestPlayer(charID identity.CharacterID, name string, faction uint32, starterInit bool) *Player {
	p := NewPlayer()
	ch := new(model.Character)
	ch.SetId(int64(charID))
	ch.SetOwner(int64(charID))
	ch.SetSchema(characterSchema)
	ch.SetName(name)
	ch.SetFaction(faction)
	ch.SetMapId(DefaultMapID)
	ch.SetSceneId(DefaultSceneID)
	ch.SetSaveVersion(1)
	if starterInit {
		ch.SetStarterInit(true)
	}
	ch.CleanDirty()
	cache := NewCharacterCache(nil, identity.AccountID(charID), charID)
	cache.Bind(ch)
	p.BindCharacter(cache)
	return p
}

func newCustomBagTestPlayer(charID identity.CharacterID, capacity int, templates map[uint64]iface.ItemTemplate) *Player {
	p := newBoundTestPlayer(charID, "TestHero", 1, true)
	bagMod := giface.GetMust[iface.IBag](p).(*bag.Bag)
	bagMod.Capacity = capacity
	if templates != nil {
		bagMod.Templates = templates
	}
	return p
}

func TestNewPlayerModulesAndLifecycle(t *testing.T) {
	p := NewPlayer()
	p.InitModules()

	baseMod, ok := p.GetModule[iface.IBase]()
	if !ok || baseMod == nil {
		t.Fatal("expected IBase registered")
	}
	bagMod, ok := p.GetModule[iface.IBag]()
	if !ok || bagMod == nil {
		t.Fatal("expected IBag registered")
	}
	equipMod, ok := p.GetModule[iface.IEquip]()
	if !ok || equipMod == nil {
		t.Fatal("expected IEquip registered")
	}
	walletMod, ok := p.GetModule[iface.IWallet]()
	if !ok || walletMod == nil {
		t.Fatal("expected IWallet registered")
	}
	questMod, ok := p.GetModule[iface.IQuest]()
	if !ok || questMod == nil {
		t.Fatal("expected IQuest registered")
	}
	mountMod, ok := p.GetModule[iface.IMount]()
	if !ok || mountMod == nil {
		t.Fatal("expected IMount registered")
	}
	achMod, ok := p.GetModule[iface.IAchievement]()
	if !ok || achMod == nil {
		t.Fatal("expected IAchievement registered")
	}
	attrMod, ok := p.GetModule[iface.IAttr]()
	if !ok || attrMod == nil {
		t.Fatal("expected IAttr registered")
	}
	mailMod, ok := p.GetModule[iface.IMails]()
	if !ok || mailMod == nil {
		t.Fatal("expected IMails registered")
	}

	if bagMod.GetEntity() != p {
		t.Fatal("expected bag module entity to be player")
	}
	if giface.GetMust[iface.IEquip](bagMod.GetEntity()) != equipMod {
		t.Fatal("expected cross-module lookup to return same equip instance")
	}
	if got := len(p.Modules()); got != 9 {
		t.Fatalf("expected 9 modules, got %d", got)
	}

	// Verify Mails works directly after OnInit (without redundant ensureInit calls)
	mailMod.SendMail(&pbi.MailTemplate{Title: "Hello", Content: "World"})
	if code := mailMod.ReadMail(1); code != ret.Code_ok {
		t.Fatalf("expected ReadMail ok after OnInit, got %v", code)
	}
	if got := mailMod.GetMails([]uint64{1}); len(got) != 1 || got[0].Title != "Hello" {
		t.Fatalf("unexpected GetMails result: %+v", got)
	}
}
