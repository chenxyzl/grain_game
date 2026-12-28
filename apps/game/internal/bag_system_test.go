package internal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
	"go.mongodb.org/mongo-driver/bson"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/game/internal/impl/bag"
	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/table"
	"grain_game/proto/gen/ret"
)

type customTeleportHandler struct {
	called   int
	lastArgs string
}

func (*customTeleportHandler) SelfConsumes() bool { return false }

func (*customTeleportHandler) Validate(u *iface.ItemUseContext) error {
	if u.Param == "" {
		return errors.New("destination param required")
	}
	return nil
}

func (h *customTeleportHandler) Execute(u *iface.ItemUseContext) (*iface.ItemUseResult, error) {
	h.called++
	h.lastArgs = u.Param
	return &iface.ItemUseResult{EffectType: "custom_teleport"}, nil
}

func TestStructuredTemplateIDLayoutHelpers(t *testing.T) {
	if iface.ItemCategoryOf(iface.TplGuardianRing) != iface.ItemCategoryEquipment ||
		iface.ItemSubTypeOf(iface.TplGuardianRing) != iface.SubTypeAccessory ||
		iface.ItemSeqOf(iface.TplGuardianRing) != 1 {
		t.Fatalf("unexpected ring ID breakdown: cat=%d sub=%d seq=%d",
			iface.ItemCategoryOf(iface.TplGuardianRing),
			iface.ItemSubTypeOf(iface.TplGuardianRing),
			iface.ItemSeqOf(iface.TplGuardianRing))
	}
	if iface.ItemCategoryOf(iface.TplSupplyChest) != iface.ItemCategoryConsumable ||
		iface.ItemSubTypeOf(iface.TplSupplyChest) != iface.SubTypeLootBox {
		t.Fatalf("unexpected chest ID breakdown: cat=%d sub=%d",
			iface.ItemCategoryOf(iface.TplSupplyChest), iface.ItemSubTypeOf(iface.TplSupplyChest))
	}
	if got := iface.MakeItemTemplateID(iface.SubTypeWeapon, 2); got != iface.TplFrontierGreatsword {
		t.Fatalf("MakeItemTemplateID mismatch: got %d want %d", got, iface.TplFrontierGreatsword)
	}
}

func TestBagPartitionedContainersStackSplittingAndBatchAtomicity(t *testing.T) {
	p := newBoundTestPlayer(9101, "BagHero", 1, true)
	bagMod := giface.GetMust[iface.IBag](p).(*bag.Bag)
	bagMod.DefaultCapacities = map[iface.BagType]int32{
		iface.BagMain:     3,
		iface.BagMaterial: 2,
		iface.BagQuest:    2,
	}

	// 1. Auto-routing by ID-derived category into BagMain / BagMaterial / BagQuest.
	if err := bagMod.AddItem(iface.BagItem{TemplateID: iface.TplIronSword, Count: 1}); err != nil {
		t.Fatal(err)
	}
	if err := bagMod.AddItem(iface.BagItem{TemplateID: iface.TplWolfPelt, Count: 12}); err != nil {
		t.Fatal(err)
	}
	if err := bagMod.AddItem(iface.BagItem{TemplateID: iface.TplPatrolOrders, Count: 1}); err != nil {
		t.Fatal(err)
	}
	if bagMod.BagCount(iface.BagMain) != 1 || bagMod.BagCount(iface.BagMaterial) != 1 || bagMod.BagCount(iface.BagQuest) != 1 {
		t.Fatalf("unexpected container routing: main=%d mat=%d quest=%d",
			bagMod.BagCount(iface.BagMain), bagMod.BagCount(iface.BagMaterial), bagMod.BagCount(iface.BagQuest))
	}
	// Quest item has BindOnPickup -> automatically bound.
	questItems := bagMod.ListBag(iface.BagQuest)
	if len(questItems) != 1 || !questItems[0].Bound || questItems[0].Category != iface.ItemCategoryQuest || questItems[0].SubType != iface.SubTypeQuestToken {
		t.Fatalf("expected bound quest item in BagQuest, got %+v", questItems)
	}

	// 2. Multi-stack partial fill & overflow split:
	if err := bagMod.AddItem(iface.BagItem{TemplateID: iface.TplHealthPotion, Count: 18}); err != nil {
		t.Fatal(err)
	}
	if err := bagMod.AddItem(iface.BagItem{TemplateID: iface.TplHealthPotion, Count: 22}); err != nil {
		t.Fatal(err)
	}
	if bagMod.BagCount(iface.BagMain) != 3 || bagMod.CountByTemplate(iface.TplHealthPotion) != 40 {
		t.Fatalf("expected 3 slots and 40 potions, got slots=%d count=%d", bagMod.BagCount(iface.BagMain), bagMod.CountByTemplate(iface.TplHealthPotion))
	}
	if err := bagMod.AddItem(iface.BagItem{TemplateID: iface.TplHealthPotion, Count: 1}); !errors.Is(err, iface.ErrBagFull) {
		t.Fatalf("expected ErrBagFull for BagMain, got %v", err)
	}
	if err := bagMod.AddItem(iface.BagItem{TemplateID: iface.TplWolfPelt, Count: 25}); err != nil {
		t.Fatalf("expected BagMaterial independent of BagMain full: %v", err)
	}
	if bagMod.BagCount(iface.BagMaterial) != 2 || bagMod.CountByTemplate(iface.TplWolfPelt) != 37 {
		t.Fatalf("unexpected material state: slots=%d count=%d", bagMod.BagCount(iface.BagMaterial), bagMod.CountByTemplate(iface.TplWolfPelt))
	}

	// 3. Batch atomicity: BagQuest has 1 free slot; adding 2 items fails atomically without adding the 1st.
	if _, err := bagMod.AddItemsBatch([]iface.BagItem{
		{TemplateID: iface.TplPatrolOrders, Count: 1},
		{TemplateID: iface.TplPatrolOrders, Count: 1},
	}); !errors.Is(err, iface.ErrBagFull) {
		t.Fatalf("expected atomic ErrBagFull on batch, got %v", err)
	}
	if bagMod.BagCount(iface.BagQuest) != 1 {
		t.Fatalf("failed batch partially mutated BagQuest: slots=%d", bagMod.BagCount(iface.BagQuest))
	}

	// 4. Stack key isolation: bound vs unbound items must NOT merge even for same template.
	p2 := newBoundTestPlayer(9102, "StackKeyHero", 1, true)
	b2 := giface.GetMust[iface.IBag](p2)
	if err := b2.AddItem(iface.BagItem{TemplateID: iface.TplHealthPotion, Count: 5, Bound: false}); err != nil {
		t.Fatal(err)
	}
	if err := b2.AddItem(iface.BagItem{TemplateID: iface.TplHealthPotion, Count: 5, Bound: true}); err != nil {
		t.Fatal(err)
	}
	if b2.BagCount(iface.BagMain) != 2 {
		t.Fatalf("bound and unbound items must occupy separate stacks, got %d slots", b2.BagCount(iface.BagMain))
	}
}

func TestBagUseRegistryCategorySubTypeHandlersWithRollbackAndCooldown(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	p := newBoundTestPlayer(9201, "UseHero", 1, true)
	bagMod := giface.GetMust[iface.IBag](p).(*bag.Bag)
	bagMod.NowFn = func() time.Time { return now }
	equipMod := giface.GetMust[iface.IEquip](p)
	walletMod := giface.GetMust[iface.IWallet](p)
	mountMod := giface.GetMust[iface.IMount](p)
	ctx := context.Background()

	// 1. Category-dispatched Equipment Use (1_xx_xxxx -> CategoryEquipment -> EquipItemHandler) + BoE!
	if err := bagMod.AddItem(iface.BagItem{TemplateID: iface.TplGuardianRing, Count: 1}); err != nil {
		t.Fatal(err)
	}
	ringUID := bagMod.ListBag(iface.BagMain)[0].UID
	resEq, err := bagMod.Use(ctx, &iface.ClientCall{}, iface.ItemUseRequest{ItemUID: ringUID, Count: 1})
	if err != nil || resEq.EquippedSlot != iface.SlotAccessory || resEq.EffectType != iface.EffectEquip {
		t.Fatalf("equip via Use failed: res=%+v err=%v", resEq, err)
	}
	if eq := equipMod.ListEquipped()[iface.SlotAccessory]; eq.UID != ringUID || !eq.Bound {
		t.Fatalf("expected Guardian Ring equipped & bound (BoE), got %+v", eq)
	}
	if err := equipMod.Unequip(iface.SlotAccessory); err != nil {
		t.Fatal(err)
	}
	if it, ok := bagMod.GetItem(ringUID); !ok || !it.Bound {
		t.Fatalf("unequipped BoE item must remain bound, got ok=%v it=%+v", ok, it)
	}

	// 2. SubType-dispatched CurrencyPouch (203_xxxx) batch use (count=5 -> +500 gold; +100 from first_equip = 600).
	_ = bagMod.AddItem(iface.BagItem{TemplateID: iface.TplGoldPouch, Count: 6})
	var pouchUID identity.ItemUID
	for _, it := range bagMod.ListBag(iface.BagMain) {
		if it.TemplateID == iface.TplGoldPouch {
			pouchUID = it.UID
		}
	}
	resGold, err := bagMod.Use(ctx, &iface.ClientCall{}, iface.ItemUseRequest{ItemUID: pouchUID, Count: 5})
	if err != nil || resGold.GoldDelta != 500 || resGold.RemainingCount != 1 || walletMod.Balance(iface.CurrencyGold) != 600 {
		t.Fatalf("batch gold pouch failed: res=%+v gold=%d err=%v", resGold, walletMod.Balance(iface.CurrencyGold), err)
	}

	// 3. SubType-dispatched Potion (201_xxxx): non-batchable + rollback on full HP + cooldown!
	_ = bagMod.AddItem(iface.BagItem{TemplateID: iface.TplHealthPotion, Count: 3})
	var potUID identity.ItemUID
	for _, it := range bagMod.ListBag(iface.BagMain) {
		if it.TemplateID == iface.TplHealthPotion {
			potUID = it.UID
		}
	}
	if _, err := bagMod.Use(ctx, &iface.ClientCall{}, iface.ItemUseRequest{ItemUID: potUID, Count: 2}); !errors.Is(err, iface.ErrItemNotBatchUsable) {
		t.Fatalf("expected ErrItemNotBatchUsable for potion, got %v", err)
	}
	fullHPCall := &iface.ClientCall{
		ApplyCombatEffect: func(_ context.Context, _ iface.CombatItemEffectRequest) (*iface.CombatItemEffectReply, error) {
			return nil, errors.New("unit is already at full hp")
		},
	}
	if _, err := bagMod.Use(ctx, fullHPCall, iface.ItemUseRequest{ItemUID: potUID, Count: 1}); err == nil {
		t.Fatal("expected full HP rejection")
	}
	if got, _ := bagMod.GetItem(potUID); got.Count != 3 || bagMod.CooldownEndMs("potion_hp") != 0 {
		t.Fatalf("failed Use must rollback count and skip cooldown: item=%+v cd=%d", got, bagMod.CooldownEndMs("potion_hp"))
	}
	healCall := &iface.ClientCall{
		ApplyCombatEffect: func(_ context.Context, req iface.CombatItemEffectRequest) (*iface.CombatItemEffectReply, error) {
			if req.EffectID != "eff_potion_heal" {
				return nil, errors.New("unexpected combat effect id: " + req.EffectID)
			}
			return &iface.CombatItemEffectReply{Healed: 250, CurrentHP: 850, MaxHP: 1000}, nil
		},
	}
	resHeal, err := bagMod.Use(ctx, healCall, iface.ItemUseRequest{ItemUID: potUID, Count: 1})
	if err != nil || resHeal.Healed != 250 || resHeal.RemainingCount != 2 || resHeal.CooldownGroup != "potion_hp" {
		t.Fatalf("heal potion failed: res=%+v err=%v", resHeal, err)
	}
	if _, err := bagMod.Use(ctx, healCall, iface.ItemUseRequest{ItemUID: potUID, Count: 1}); !errors.Is(err, iface.ErrItemOnCooldown) {
		t.Fatalf("expected ErrItemOnCooldown, got %v", err)
	}
	now = now.Add(3100 * time.Millisecond)
	if resHeal2, err := bagMod.Use(ctx, healCall, iface.ItemUseRequest{ItemUID: potUID, Count: 1}); err != nil || resHeal2.RemainingCount != 1 {
		t.Fatalf("expected potion usable after cooldown, res=%+v err=%v", resHeal2, err)
	}

	// 4. SubType-dispatched MountToken (205_xxxx): unlocks Mount #2 once, rejects duplicate without consuming!
	_ = bagMod.AddItem(iface.BagItem{TemplateID: iface.TplWarhorseWhistle, Count: 1})
	_ = bagMod.AddItem(iface.BagItem{TemplateID: iface.TplWarhorseWhistle, Count: 1})
	var whistles []identity.ItemUID
	for _, it := range bagMod.ListBag(iface.BagMain) {
		if it.TemplateID == iface.TplWarhorseWhistle {
			whistles = append(whistles, it.UID)
		}
	}
	if resM, err := bagMod.Use(ctx, &iface.ClientCall{}, iface.ItemUseRequest{ItemUID: whistles[0], Count: 1}); err != nil || resM.UnlockedMountID != 2 || !mountMod.HasMount(2) {
		t.Fatalf("unlock mount failed: res=%+v has=%v err=%v", resM, mountMod.HasMount(2), err)
	}
	if _, err := bagMod.Use(ctx, &iface.ClientCall{}, iface.ItemUseRequest{ItemUID: whistles[1], Count: 1}); !errors.Is(err, iface.ErrMountAlreadyOwned) {
		t.Fatalf("expected ErrMountAlreadyOwned for duplicate token, got %v", err)
	}
	if _, exists := bagMod.GetItem(whistles[1]); !exists {
		t.Fatal("duplicate mount token must NOT be consumed on validation failure")
	}

	// 5. SubType-dispatched LootBox (204_xxxx): opens using freed slot when bag is full!
	pBox := newBoundTestPlayer(9202, "LootHero", 1, true)
	bBox := giface.GetMust[iface.IBag](pBox).(*bag.Bag)
	bBox.DefaultCapacities = map[iface.BagType]int32{iface.BagMain: 1, iface.BagMaterial: 10, iface.BagQuest: 10}
	_ = bBox.AddItem(iface.BagItem{TemplateID: iface.TplSupplyChest, Count: 1})
	chestUID := bBox.ListBag(iface.BagMain)[0].UID
	resBox, err := bBox.Use(ctx, &iface.ClientCall{}, iface.ItemUseRequest{ItemUID: chestUID, Count: 1})
	if err != nil || resBox.GoldDelta != 150 || len(resBox.GrantedItems) != 1 || bBox.CountByTemplate(iface.TplHealthPotion) != 2 {
		t.Fatalf("loot box using freed slot failed: res=%+v err=%v", resBox, err)
	}

	// 6. SubType-dispatched BagExpansion (206_xxxx): permanently expands BagMain and rejects once maxed!
	pExp := newBoundTestPlayer(9203, "ExpandHero", 1, true)
	bExp := giface.GetMust[iface.IBag](pExp).(*bag.Bag)
	bExp.DefaultCapacities = map[iface.BagType]int32{iface.BagMain: 40, iface.BagMaterial: 60, iface.BagQuest: 30}
	bExp.MaxCapacities = map[iface.BagType]int32{iface.BagMain: 48, iface.BagMaterial: 200, iface.BagQuest: 60}
	_ = bExp.AddItem(iface.BagItem{TemplateID: iface.TplBagExpansionScroll, Count: 2})
	scrollUID := bExp.ListBag(iface.BagMain)[0].UID
	if resE, err := bExp.Use(ctx, &iface.ClientCall{}, iface.ItemUseRequest{ItemUID: scrollUID, Count: 1}); err != nil || resE.NewBagCapacity != 48 || bExp.BagCapacity(iface.BagMain) != 48 {
		t.Fatalf("expand bag failed: res=%+v cap=%d err=%v", resE, bExp.BagCapacity(iface.BagMain), err)
	}
	if _, err := bExp.Use(ctx, &iface.ClientCall{}, iface.ItemUseRequest{ItemUID: scrollUID, Count: 1}); !errors.Is(err, iface.ErrBagCapacityMaxed) {
		t.Fatalf("expected ErrBagCapacityMaxed when already at ceiling, got %v", err)
	}

	// 7. Extensibility by SubType (ZERO UseEffect.Type needed!):
	// Register a brand-new SubType 207 (207_xxxx = Teleport Scroll) directly by SubType!
	const (
		subTypeTeleport iface.ItemSubType = 207
		tplTownPortal   uint64            = 2070001
	)
	customH := &customTeleportHandler{}
	bagMod.Templates = iface.DefaultItemTemplates()
	bagMod.Templates[tplTownPortal] = iface.ItemTemplate{
		TemplateID: tplTownPortal,
		Name:       "Town Portal Scroll",
		BagType:    iface.BagMain,
		MaxStack:   10,
		Flags:      iface.FlagDiscardable,
	}
	bagMod.RegisterSubTypeHandler(subTypeTeleport, customH)
	_ = bagMod.AddItem(iface.BagItem{TemplateID: tplTownPortal, Count: 2})
	var tpUID identity.ItemUID
	for _, it := range bagMod.ListBag(iface.BagMain) {
		if it.TemplateID == tplTownPortal {
			tpUID = it.UID
		}
	}
	if _, err := bagMod.Use(ctx, &iface.ClientCall{}, iface.ItemUseRequest{ItemUID: tpUID, Count: 1}); err == nil {
		t.Fatal("expected custom Validate to reject empty param")
	}
	if resTP, err := bagMod.Use(ctx, &iface.ClientCall{}, iface.ItemUseRequest{ItemUID: tpUID, Count: 1, Param: "dawn_plaza"}); err != nil || customH.called != 1 || customH.lastArgs != "dawn_plaza" || resTP.RemainingCount != 1 {
		t.Fatalf("custom SubType handler execution failed: res=%+v called=%d arg=%q err=%v", resTP, customH.called, customH.lastArgs, err)
	}
}

func TestBagSplitSortLockDiscardTimedExpiryAndPersistence(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	store := NewMemoryCharacterStore()
	ctx := context.Background()
	created, err := store.Create(ctx, 9300, "s1", "LifecycleHero", "req-bag-life")
	if err != nil {
		t.Fatal(err)
	}
	charID := identity.CharacterID(created.GetId())
	created.SetStarterInit(true)
	_, _ = store.SaveCharacterDirty(ctx, created, created.GetSaveVersion())

	spy := &flakySaveStore{CharacterStore: store}
	cache := NewCharacterCache(spy, 9300, charID)
	if _, err := cache.Load(ctx); err != nil {
		t.Fatal(err)
	}
	p := NewPlayer()
	p.BindCharacter(cache)
	bagMod := giface.GetMust[iface.IBag](p).(*bag.Bag)
	bagMod.NowFn = func() time.Time { return now }

	// Add timed template (203_0002, 60s duration)
	const tplTimedGoldPouch uint64 = 2030002
	bagMod.Templates = iface.DefaultItemTemplates()
	bagMod.Templates[tplTimedGoldPouch] = iface.ItemTemplate{
		TemplateID:        tplTimedGoldPouch,
		Name:              "Event Gold Pouch",
		Quality:           iface.QualityEpic,
		BagType:           iface.BagMain,
		MaxStack:          10,
		Flags:             iface.FlagDiscardable,
		ExpireType:        iface.ExpireDuration,
		ExpireDurationSec: 60,
		UseEffect:         iface.ItemUseEffect{Type: iface.EffectGrantCurrency, Currency: iface.CurrencyGold, CurrencyAmount: 50},
	}

	// 1. Split -> Lock -> Sort compaction
	_ = bagMod.AddItem(iface.BagItem{TemplateID: iface.TplHealthPotion, Count: 15})
	potUID := bagMod.ListBag(iface.BagMain)[0].UID
	src, createdSplit, err := bagMod.Split(potUID, 6)
	if err != nil || src.Count != 9 || createdSplit.Count != 6 || src.UID == createdSplit.UID {
		t.Fatalf("split failed: src=%+v created=%+v err=%v", src, createdSplit, err)
	}
	if bagMod.BagCount(iface.BagMain) != 2 {
		t.Fatalf("expected 2 stacks after split, got %d", bagMod.BagCount(iface.BagMain))
	}
	if err := bagMod.SetLocked(createdSplit.UID, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := bagMod.Discard(createdSplit.UID, 1); !errors.Is(err, iface.ErrItemLocked) {
		t.Fatalf("expected ErrItemLocked on discard, got %v", err)
	}
	if _, err := bagMod.Use(ctx, &iface.ClientCall{}, iface.ItemUseRequest{ItemUID: createdSplit.UID, Count: 1}); !errors.Is(err, iface.ErrItemLocked) {
		t.Fatalf("expected ErrItemLocked on use, got %v", err)
	}
	if err := bagMod.SetLocked(createdSplit.UID, false); err != nil {
		t.Fatal(err)
	}
	sorted, merged := bagMod.Sort(iface.BagMain)
	if merged != 1 || len(sorted) != 1 || sorted[0].Count != 15 {
		t.Fatalf("sort compaction failed: merged=%d sorted=%+v", merged, sorted)
	}

	// 2. Discard: quest item refuses discard; potion allows partial discard.
	_ = bagMod.AddItem(iface.BagItem{TemplateID: iface.TplPatrolOrders, Count: 1})
	qUID := bagMod.ListBag(iface.BagQuest)[0].UID
	if _, _, err := bagMod.Discard(qUID, 1); !errors.Is(err, iface.ErrItemNotDiscardable) {
		t.Fatalf("expected ErrItemNotDiscardable for quest item, got %v", err)
	}
	if rem, left, err := bagMod.Discard(sorted[0].UID, 5); err != nil || rem != 5 || left != 10 {
		t.Fatalf("partial discard failed: rem=%d left=%d err=%v", rem, left, err)
	}

	// 3. Timed item expiry: lazy check on Use + periodic OnTickFun sweep!
	_ = bagMod.AddItem(iface.BagItem{TemplateID: tplTimedGoldPouch, Count: 2})
	_ = bagMod.AddItem(iface.BagItem{TemplateID: tplTimedGoldPouch, Count: 1, ExpireAt: now.Unix() + 120})
	var shortUID identity.ItemUID
	for _, it := range bagMod.ListBag(iface.BagMain) {
		if it.TemplateID == tplTimedGoldPouch && it.ExpireAt == now.Unix()+60 {
			shortUID = it.UID
		}
	}
	if shortUID <= 0 {
		t.Fatal("expected short-lived timed item")
	}
	now = now.Add(61 * time.Second)
	if _, err := bagMod.Use(ctx, &iface.ClientCall{}, iface.ItemUseRequest{ItemUID: shortUID, Count: 1}); !errors.Is(err, iface.ErrItemExpired) {
		t.Fatalf("expected ErrItemExpired on lazy Use, got %v", err)
	}
	if _, exists := bagMod.GetItem(shortUID); exists {
		t.Fatal("expired item should be lazily removed on Use")
	}
	now = now.Add(65 * time.Second)
	bagMod.OnTickFun(now.Unix())
	if bagMod.CountByTemplate(tplTimedGoldPouch) != 0 {
		t.Fatalf("expected OnTickFun to sweep all expired timed items, remaining=%d", bagMod.CountByTemplate(tplTimedGoldPouch))
	}

	// 4. Persist capacities + locked flag via gsgen incremental delta & verify reload!
	if _, err := bagMod.ExpandBag(iface.BagMain, 8); err != nil {
		t.Fatal(err)
	}
	if err := bagMod.SetLocked(sorted[0].UID, true); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(ctx, SaveDirty); err != nil {
		t.Fatal(err)
	}
	if _, err := bagMod.ExpandBag(iface.BagMain, 4); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(ctx, SaveDirty); err != nil {
		t.Fatal(err)
	}
	setOps, _ := spy.lastDelta["$set"].(bson.M)
	if setOps["bag.capacities.1"] != int32(52) {
		t.Fatalf("expected targeted incremental bag.capacities.1=52, got %#v", spy.lastDelta)
	}

	cache2 := NewCharacterCache(store, 9300, charID)
	if _, err := cache2.Load(ctx); err != nil {
		t.Fatal(err)
	}
	p2 := NewPlayer()
	p2.BindCharacter(cache2)
	b2 := giface.GetMust[iface.IBag](p2)
	if b2.BagCapacity(iface.BagMain) != 52 {
		t.Fatalf("expected reloaded BagMain capacity=52, got %d", b2.BagCapacity(iface.BagMain))
	}
	if reloadedPot, ok := b2.GetItem(sorted[0].UID); !ok || !reloadedPot.Locked || reloadedPot.Count != 10 {
		t.Fatalf("expected reloaded locked potion x10, got ok=%v item=%+v", ok, reloadedPot)
	}
	if b2.BagCount(iface.BagQuest) != 1 {
		t.Fatalf("expected reloaded BagQuest item preserved, got %d", b2.BagCount(iface.BagQuest))
	}
}

func TestInventoryRPCUseItemHealAndBuffEndToEndWithWorldCombatActor(t *testing.T) {
	hub, sys, _, _ := startCombatTestHub(t, 3*time.Second)
	p := newBoundTestPlayerWithHub(hub, 9401, "PotionHero", 1, false)
	hub.RegisterPlayerCombat(p, true)
	waitCombatUnitRegistered(t, sys, 9401, false)

	ctx := context.Background()
	call := func(rpcID ret.Rpc_Id, req proto.Message, out proto.Message) *ret.ReplyPack {
		var data []byte
		if req != nil {
			data, _ = proto.Marshal(req)
		}
		rep := hub.HandleRPC(ctx, p, "", &ret.ReqPack{Sn: 1, RpcId: int32(rpcID), Data: data}, nil)
		if rep.Code == 0 && out != nil && len(rep.Data) > 0 {
			if err := proto.Unmarshal(rep.Data, out); err != nil {
				t.Fatal(err)
			}
		}
		return rep
	}

	bagMod := giface.GetMust[iface.IBag](p)
	_ = bagMod.AddItem(iface.BagItem{TemplateID: iface.TplHealthPotion, Count: 2})
	_ = bagMod.AddItem(iface.BagItem{TemplateID: iface.TplFuryElixir, Count: 1})

	var inv ret.GetInventory_Reply
	if rep := call(ret.Rpc_GetInventory, &ret.GetInventory_Request{}, &inv); rep.Code != 0 || len(inv.Containers) != 3 {
		t.Fatalf("GetInventory failed: rep=%+v containers=%d", rep, len(inv.Containers))
	}
	var potUID, elixirUID int64
	for _, it := range inv.Bag {
		if it.TemplateId == iface.TplHealthPotion {
			potUID = it.Uid
		}
		if it.TemplateId == iface.TplFuryElixir {
			elixirUID = it.Uid
		}
	}

	if rep := call(ret.Rpc_UseItem, &ret.UseItem_Request{ItemUid: potUID, Count: 1}, nil); rep.Code == 0 {
		t.Fatal("expected full-HP Health Potion rejection")
	}
	if bagMod.CountByTemplate(iface.TplHealthPotion) != 2 {
		t.Fatalf("expected potion rolled back to 2 on full HP, got %d", bagMod.CountByTemplate(iface.TplHealthPotion))
	}

	var elixirOut ret.UseItem_Reply
	if rep := call(ret.Rpc_UseItem, &ret.UseItem_Request{ItemUid: elixirUID, Count: 1}, &elixirOut); rep.Code != 0 || !elixirOut.BuffApplied || elixirOut.CooldownGroup != "elixir_atk" {
		t.Fatalf("Fury Elixir RPC failed: rep=%+v out=%+v", rep, &elixirOut)
	}

	npc1Spawn := combat.MonsterSpawnPos(1)
	hub.SyncMovement("", 9401, &ret.Move_Reply{X: npc1Spawn.X - 100, Y: npc1Spawn.Y, NonCombat: false})
	waitCombatUnitRegistered(t, sys, 9401, false)

	if rep := call(ret.Rpc_SelectTarget, &ret.SelectTarget_Request{TargetId: 1, Npc: true}, nil); rep.Code != 0 {
		t.Fatalf("select npc failed: %+v", rep)
	}
	var slashOut ret.CastSkill_Reply
	if rep := call(ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 1, CastId: "elixir-slash"}, &slashOut); rep.Code != 0 || slashOut.Damage != 200 || slashOut.CounterDamage <= 0 {
		t.Fatalf("expected buffed damage=200 & counter damage, got rep=%+v out=%+v", rep, &slashOut)
	}

	var healOut ret.UseItem_Reply
	if rep := call(ret.Rpc_UseItem, &ret.UseItem_Request{ItemUid: potUID, Count: 1}, &healOut); rep.Code != 0 || healOut.Healed <= 0 || healOut.CurrentHp != healOut.MaxHp || healOut.RemainingCount != 1 {
		t.Fatalf("Health Potion RPC heal failed: rep=%+v out=%+v", rep, &healOut)
	}

	var sortOut ret.SortBag_Reply
	if rep := call(ret.Rpc_SortBag, &ret.SortBag_Request{BagType: ret.BagType_BAG_MAIN}, &sortOut); rep.Code != 0 || len(sortOut.Containers) != 3 {
		t.Fatalf("SortBag RPC failed: rep=%+v out=%+v", rep, &sortOut)
	}
}

func TestBagDrivenByRealExcelTablesAndHotReload(t *testing.T) {
	t.Cleanup(table.ResetForTest)

	// 1. Load real table/*.xlsx and verify every compiled template matches DefaultItemTemplates identically!
	if err := table.Reload("../../../table"); err != nil {
		t.Fatalf("load real table dir failed: %v", err)
	}
	excelCatalog := iface.ActiveItemTemplates()
	defaults := iface.DefaultItemTemplates()
	if len(excelCatalog) != len(defaults) {
		t.Fatalf("excel catalog count=%d != default count=%d", len(excelCatalog), len(defaults))
	}
	for id, want := range defaults {
		got, ok := excelCatalog[id]
		if !ok {
			t.Fatalf("template %d missing from table/物品.xlsx", id)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("template %d mismatch between Excel and defaults:\ngot:  %+v\nwant: %+v", id, got, want)
		}
	}

	// 2. Drive real PlayerActor Bag exclusively from Excel tables!
	p := newBoundTestPlayer(9501, "ExcelHero", 1, true)
	bagMod := giface.GetMust[iface.IBag](p)
	walletMod := giface.GetMust[iface.IWallet](p)
	ctx := context.Background()

	if err := bagMod.AddItem(iface.BagItem{TemplateID: iface.TplSupplyChest, Count: 1}); err != nil {
		t.Fatal(err)
	}
	chestUID := bagMod.ListBag(iface.BagMain)[0].UID
	resBox, err := bagMod.Use(ctx, &iface.ClientCall{}, iface.ItemUseRequest{ItemUID: chestUID, Count: 1})
	if err != nil || resBox.GoldDelta != 150 || bagMod.CountByTemplate(iface.TplHealthPotion) != 2 {
		t.Fatalf("Excel-driven loot box failed: res=%+v potions=%d err=%v", resBox, bagMod.CountByTemplate(iface.TplHealthPotion), err)
	}

	// 3. Hot-reload test: change Gold Pouch effect (id=4) param1 from 100 -> 250 without restarting PlayerActor!
	tmp := t.TempDir()
	xlsxFiles, err := filepath.Glob(filepath.Join("../../../table", "*.xlsx"))
	if err != nil || len(xlsxFiles) == 0 {
		t.Fatalf("glob table xlsx failed: %v (count=%d)", err, len(xlsxFiles))
	}
	for _, src := range xlsxFiles {
		raw, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, filepath.Base(src)), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	effPath := filepath.Join(tmp, "效果.xlsx")
	ef, err := excelize.OpenFile(effPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := ef.SetCellValue("效果", "E10", 250); err != nil {
		t.Fatal(err)
	}
	if err := ef.Save(); err != nil {
		t.Fatal(err)
	}
	_ = ef.Close()

	if err := table.Reload(tmp); err != nil {
		t.Fatalf("hot reload failed: %v", err)
	}
	if err := bagMod.AddItem(iface.BagItem{TemplateID: iface.TplGoldPouch, Count: 1}); err != nil {
		t.Fatal(err)
	}
	var pouchUID identity.ItemUID
	for _, it := range bagMod.ListBag(iface.BagMain) {
		if it.TemplateID == iface.TplGoldPouch {
			pouchUID = it.UID
		}
	}
	goldBefore := walletMod.Balance(iface.CurrencyGold)
	resHot, err := bagMod.Use(ctx, &iface.ClientCall{}, iface.ItemUseRequest{ItemUID: pouchUID, Count: 1})
	if err != nil || resHot.GoldDelta != 250 || walletMod.Balance(iface.CurrencyGold) != goldBefore+250 {
		t.Fatalf("hot-reloaded Gold Pouch expected +250 gold, got res=%+v delta=%d err=%v",
			resHot, walletMod.Balance(iface.CurrencyGold)-goldBefore, err)
	}
}
