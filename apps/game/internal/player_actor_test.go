package internal

import (
	"testing"
	"time"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/game/internal/impl/bag"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
)

// newBoundTestPlayer creates a standard Player with all 9 IPlayerModule implementations
// bound to an in-memory *model.Character. When starterInit is true, modules skip starter grants.
func newBoundTestPlayer(charID identity.CharacterID, name string, faction uint32, starterInit bool) *Player {
	return newBoundTestPlayerWithHub(nil, charID, name, faction, starterInit)
}

// newBoundTestPlayerWithHub mirrors production Services.NewPlayer() ordering:
// NewPlayer -> hub.BindPlayerRPCs (before EventBus freezes) -> BindCharacter.
func newBoundTestPlayerWithHub(hub *GameplayHub, charID identity.CharacterID, name string, faction uint32, starterInit bool) *Player {
	p := NewPlayer()
	if hub != nil {
		hub.BindPlayerRPCs(p)
	}
	ch := new(model.Character)
	ch.SetId(int64(charID))
	ch.SetOwner(int64(charID))
	ch.SetSchema(characterSchema)
	ch.SetSaveVersion(1)
	cb := ch.EnsureBase()
	cb.SetName(name)
	cb.SetFaction(faction)
	cb.SetMapId(DefaultMapID)
	cb.SetSceneId(DefaultSceneID)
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
	cap32 := int32(capacity)
	bagMod.DefaultCapacities = map[iface.BagType]int32{
		iface.BagMain:     cap32,
		iface.BagMaterial: cap32,
		iface.BagQuest:    cap32,
	}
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
	redDotMod, ok := p.GetModule[iface.IRedDot]()
	if !ok || redDotMod == nil {
		t.Fatal("expected IRedDot registered")
	}

	if bagMod.GetEntity() != p {
		t.Fatal("expected bag module entity to be player")
	}
	if giface.GetMust[iface.IEquip](bagMod.GetEntity()) != equipMod {
		t.Fatal("expected cross-module lookup to return same equip instance")
	}
	skillMod, ok := p.GetModule[iface.ISkill]()
	if !ok || skillMod == nil {
		t.Fatal("expected ISkill registered")
	}
	sectMod, ok := p.GetModule[iface.ISect]()
	if !ok || sectMod == nil {
		t.Fatal("expected ISect registered")
	}
	raidMod, ok := p.GetModule[iface.IRaid]()
	if !ok || raidMod == nil {
		t.Fatal("expected IRaid registered")
	}
	forgeMod, ok := p.GetModule[iface.IForge]()
	if !ok || forgeMod == nil {
		t.Fatal("expected IForge registered")
	}
	bfMod, ok := p.GetModule[iface.IBattlefield]()
	if !ok || bfMod == nil {
		t.Fatal("expected IBattlefield registered")
	}
	if got := len(p.Modules()); got != 15 {
		t.Fatalf("expected 15 modules, got %d", got)
	}

	// Verify IMails works directly after OnInit (without redundant ensureInit calls)
	now := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	if !mailMod.CheckSendRate(now, 2, time.Minute) || !mailMod.CheckSendRate(now.Add(time.Second), 2, time.Minute) {
		t.Fatal("expected first 2 sends allowed")
	}
	if mailMod.CheckSendRate(now.Add(2*time.Second), 2, time.Minute) {
		t.Fatal("expected 3rd send within window rate-limited")
	}
}

func TestPlayerIdleTimeoutReclaimAndSaveJitter(t *testing.T) {
	now := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	p := NewPlayer()
	if p.saveInterval < defaultPlayerSaveBase || p.saveInterval > defaultPlayerSaveBase+defaultPlayerSaveJitter {
		t.Fatalf("saveInterval out of jitter range: %v", p.saveInterval)
	}
	p.nowFn = func() time.Time { return now }
	p.idleTimeout = 5 * time.Minute
	p.lastActiveAt = now

	stopped := false
	p.onIdleStop = func() { stopped = true }

	// Active within idle window -> NOT stopped
	now = now.Add(4 * time.Minute)
	p.onTick()
	if stopped {
		t.Fatal("player should not stop before idleTimeout")
	}

	// Real business activity refreshes idle timer!
	p.TouchActive()
	now = now.Add(4 * time.Minute)
	p.onTick()
	if stopped {
		t.Fatal("TouchActive should have extended idle window")
	}

	// Exceeding idleTimeout without business traffic -> self-reclaims via RequestStop!
	now = now.Add(2 * time.Minute)
	p.onTick()
	if !stopped {
		t.Fatal("expected idle offline PlayerActor to trigger RequestStop")
	}
}

type invalidSubModel struct{}

type invalidDataModule struct {
	iface.BasePlayerModule[invalidSubModel]
}

type emptyStructModelModule struct {
	iface.BasePlayerModule[struct{}]
}

func TestBasePlayerModuleAutoBindingFailFastNoModelAndCleanPreservation(t *testing.T) {
	// 1. Startup reflection scan must discover all 10 Character sub-models.
	if got := iface.RegisteredSubModelCount(); got != 10 {
		t.Fatalf("expected 10 auto-discovered Character sub-models, got %d", got)
	}

	// 2. Registering a module with an unknown sub-model type must panic immediately (Fail-Fast),
	// even if it is a named empty struct (must not be confused with iface.NoModel / struct{}).
	pInvalid := NewPlayer()
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected RegisterModule to panic for unregistered sub-model type")
			}
		}()
		pInvalid.RegisterModule[*invalidDataModule](&invalidDataModule{})
	}()

	// 2b. Modules declaring iface.NoModel or struct{} must register & bind cleanly (no-op)
	// and panic if Data() is erroneously called.
	pNoModel := NewPlayer()
	emptyMod := &emptyStructModelModule{}
	pNoModel.RegisterModule[*emptyStructModelModule](emptyMod)
	chEmpty := new(model.Character)
	chEmpty.SetId(9900)
	chEmpty.SetOwner(8800)
	chEmpty.SetSchema(characterSchema)
	chEmpty.SetStarterInit(true)
	chEmpty.CleanDirty()
	cacheEmpty := NewCharacterCache(nil, 8800, 9900)
	cacheEmpty.Bind(chEmpty)
	pNoModel.BindCharacter(cacheEmpty)
	if chEmpty.IsDirty() {
		t.Fatal("binding NoModel/struct{} module must not dirty Character")
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected Data() on NoModel/struct{} module to panic")
			}
		}()
		_ = emptyMod.Data()
	}()

	// 3. Accessing Data() before BindCharacter must panic instead of silently returning nil.
	pUnbound := NewPlayer()
	pUnbound.InitModules()
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected accessing module data before BindCharacter to panic")
			}
		}()
		_ = giface.GetMust[iface.IBag](pUnbound).TotalBagCount()
	}()

	// 4. Binding a clean Character whose sub-models are absent (nil) must auto-create sub-models
	// and containers without falsely dirtying the document, while keeping gsgen parentLink active.
	p := NewPlayer()
	ch := new(model.Character)
	ch.SetId(9901)
	ch.SetOwner(8801)
	ch.SetSchema(characterSchema)
	ch.SetServerId("s1")
	ch.SetStarterInit(true)
	ch.CleanDirty()
	if ch.GetBag() != nil || ch.GetWallet() != nil {
		t.Fatal("expected absent sub-models before BindCharacter")
	}
	cache := NewCharacterCache(nil, 8801, 9901)
	cache.Bind(ch)
	if p.BindCharacter(cache) {
		t.Fatal("expected existing starterInit=true character not to run starter grants")
	}
	if ch.IsDirty() {
		t.Fatal("auto-binding absent sub-models on a clean document must NOT mark Character dirty")
	}
	if ch.GetBag() == nil || ch.GetBag().GetItems() == nil || ch.GetWallet() == nil || ch.GetWallet().GetSeenTx() == nil {
		t.Fatal("expected BindCharacter to auto-create sub-models and containers")
	}

	// Mutating through the module must propagate dirty to root Character through preserved parentLink.
	walletMod := giface.GetMust[iface.IWallet](p)
	if _, err := walletMod.Credit("tx-1", iface.CurrencyGold, 100); err != nil {
		t.Fatal(err)
	}
	if !ch.IsDirty() || ch.GetWallet().GetGold() != 100 {
		t.Fatalf("expected dirty propagation to root Character, dirty=%v gold=%d", ch.IsDirty(), ch.GetWallet().GetGold())
	}

	// 5. Re-binding to a fresh Character refreshes the module's bound pointer cleanly.
	ch2 := new(model.Character)
	ch2.SetId(9901)
	ch2.SetOwner(8801)
	ch2.SetSchema(characterSchema)
	ch2.SetStarterInit(true)
	w2 := new(model.CharWallet)
	w2.SetGold(777)
	ch2.SetWallet(w2)
	ch2.CleanDirty()
	cache2 := NewCharacterCache(nil, 8801, 9901)
	cache2.Bind(ch2)
	p.BindCharacter(cache2)
	if got := walletMod.Balance(iface.CurrencyGold); got != 777 {
		t.Fatalf("expected re-bound wallet balance=777, got %d", got)
	}
}
