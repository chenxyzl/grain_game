package internal

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/gameclock"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/idgen"
	"grain_game/apps/shared/table"
)

const (
	txSuffixGold            = ":gold"
	txSuffixGems            = ":gems"
	txSuffixRollbackGold    = ":rollback_gold"
	txSuffixRollbackGems    = ":rollback_gems"
	assetOverflowIdempPref  = "asset_overflow:"
	defaultOverflowSender   = "System"
	defaultOverflowTitle    = "Bag Full Overflow Delivery"
	defaultOverflowContent  = "Your inventory was full; remaining items have been delivered to your mailbox."
)

// OverflowPolicy controls GrantAssets behavior when inventory capacity cannot hold all items.
type OverflowPolicy uint8

const (
	// OverflowDeny rejects the entire grant before any mutation if inventory lacks space.
	OverflowDeny OverflowPolicy = iota
	// OverflowFallbackMail inserts items that fit and delivers overflow items via system mail.
	OverflowFallbackMail
)

// AssetBundle describes a multi-currency + multi-item + optional drop-table reward or cost bundle.
type AssetBundle struct {
	Gold    int64
	Gems    int64
	Items   []iface.BagItem
	DropIDs []int32
}

// AssetGrantOptions configures overflow handling and mail metadata for GrantAssets.
type AssetGrantOptions struct {
	Policy         OverflowPolicy
	Reason         string
	Mail           *MailService
	MailTemplateID uint64
	MailTitle      string
	MailContent    string
}

// AssetGrantResult summarizes the concrete effects of GrantAssets.
type AssetGrantResult struct {
	GoldCredited   int64
	GemsCredited   int64
	BagItems       []iface.BagItem
	OverflowItems  []iface.BagItem
	OverflowMailID uint64
	Deduplicated   bool
}

// AssetConsumeResult summarizes the concrete effects of ConsumeAssets.
type AssetConsumeResult struct {
	GoldDebited  int64
	GemsDebited  int64
	ItemsRemoved int32
}

// ExpandAssetBundle validates bundle fields and resolves any DropIDs from the active DropTable.
func ExpandAssetBundle(bundle AssetBundle) (gold int64, gems int64, items []iface.BagItem, err error) {
	if bundle.Gold < 0 || bundle.Gems < 0 {
		return 0, 0, nil, errcode.ErrAssetInvalidBundle.WithParams("negative_currency")
	}
	gold = bundle.Gold
	gems = bundle.Gems
	for _, it := range bundle.Items {
		if it.TemplateID == 0 || it.Count <= 0 {
			return 0, 0, nil, errcode.ErrAssetInvalidBundle.WithParams("invalid_item")
		}
		items = append(items, it)
	}
	if len(bundle.DropIDs) > 0 {
		tbl := table.Get()
		if tbl == nil || tbl.DropTable == nil {
			return 0, 0, nil, errcode.ErrAssetDropNotFound
		}
		for _, dropID := range bundle.DropIDs {
			drop := tbl.DropTable.GetById(dropID)
			if drop == nil {
				return 0, 0, nil, errcode.ErrAssetDropNotFound.WithParams(strconv.Itoa(int(dropID)))
			}
			gold += drop.GetGold()
			gems += drop.GetGems()
			if list := drop.GetParsedItems(); list != nil {
				list.Range(func(_ int, entry *table.DropEntry) bool {
					if entry != nil && entry.GetTemplateId() > 0 && entry.GetCount() > 0 {
						items = append(items, iface.BagItem{
							TemplateID: entry.GetTemplateId(),
							Count:      entry.GetCount(),
							Bound:      entry.GetBound(),
						})
					}
					return true
				})
			}
		}
	}
	return gold, gems, items, nil
}

// ConsumeAssets atomically validates and deducts currencies and bag items inside a single PlayerActor.
// Phase 1 prechecks all balances and unlocked/unexpired item counts without mutating state;
// Phase 2 executes deductions and rolls back prior deductions in reverse order if any step fails.
func ConsumeAssets(p iface.IPlayer, txID string, bundle AssetBundle, _ string) (*AssetConsumeResult, error) {
	if p == nil {
		return nil, errcode.ErrAssetInvalidBundle.WithParams("nil_player")
	}
	gold, gems, items, err := ExpandAssetBundle(bundle)
	if err != nil {
		return nil, err
	}
	walletMod := giface.GetMust[iface.IWallet](p)
	bagMod := giface.GetMust[iface.IBag](p)

	// Phase 1: precheck currencies.
	if gold > 0 && walletMod.Balance(iface.CurrencyGold) < gold {
		return nil, errcode.ErrInsufficientFunds.WithParams(string(iface.CurrencyGold), strconv.FormatInt(gold, 10))
	}
	if gems > 0 && walletMod.Balance(iface.CurrencyGems) < gems {
		return nil, errcode.ErrInsufficientFunds.WithParams(string(iface.CurrencyGems), strconv.FormatInt(gems, 10))
	}

	// Phase 1: precheck usable (unlocked & unexpired) item counts per template.
	reqItems := make(map[uint64]int32, len(items))
	itemOrder := make([]uint64, 0, len(items))
	for _, it := range items {
		if _, seen := reqItems[it.TemplateID]; !seen {
			itemOrder = append(itemOrder, it.TemplateID)
		}
		reqItems[it.TemplateID] += it.Count
	}
	if len(reqItems) > 0 {
		nowUnix := gameclock.Now().UTC().Unix()
		avail := make(map[uint64]int32, len(reqItems))
		for _, bi := range bagMod.ListBag(iface.BagAll) {
			if bi.Locked || bi.IsExpired(nowUnix) {
				continue
			}
			if _, needed := reqItems[bi.TemplateID]; needed {
				avail[bi.TemplateID] += bi.Count
			}
		}
		for _, tid := range itemOrder {
			if avail[tid] < reqItems[tid] {
				return nil, errcode.ErrAssetInsufficient.WithParams(
					strconv.FormatUint(tid, 10),
					strconv.FormatInt(int64(reqItems[tid]), 10),
				)
			}
		}
	}

	// Phase 2: deduct with automatic reverse rollback on unexpected failure.
	res := &AssetConsumeResult{}
	var goldDone, gemsDone bool
	type removedRecord struct {
		tid   uint64
		count int32
	}
	var removed []removedRecord

	rollback := func() {
		for i := len(removed) - 1; i >= 0; i-- {
			r := removed[i]
			_ = bagMod.AddItem(iface.BagItem{UID: idgen.NextItemUID(), TemplateID: r.tid, Count: r.count})
		}
		if gemsDone && gems > 0 {
			_, _ = walletMod.Credit(txID+txSuffixRollbackGems, iface.CurrencyGems, gems)
		}
		if goldDone && gold > 0 {
			_, _ = walletMod.Credit(txID+txSuffixRollbackGold, iface.CurrencyGold, gold)
		}
	}

	if gold > 0 {
		tx := ""
		if txID != "" {
			tx = txID + txSuffixGold
		}
		if _, err := walletMod.Debit(tx, iface.CurrencyGold, gold); err != nil {
			rollback()
			return nil, errcode.ErrInsufficientFunds.WithParams(string(iface.CurrencyGold))
		}
		goldDone = true
		res.GoldDebited = gold
	}
	if gems > 0 {
		tx := ""
		if txID != "" {
			tx = txID + txSuffixGems
		}
		if _, err := walletMod.Debit(tx, iface.CurrencyGems, gems); err != nil {
			rollback()
			return nil, errcode.ErrInsufficientFunds.WithParams(string(iface.CurrencyGems))
		}
		gemsDone = true
		res.GemsDebited = gems
	}
	for _, tid := range itemOrder {
		need := reqItems[tid]
		n, err := bagMod.RemoveItem(0, tid, need)
		if err != nil || n != need {
			if n > 0 {
				removed = append(removed, removedRecord{tid: tid, count: n})
			}
			rollback()
			return nil, errcode.ErrAssetInsufficient.WithParams(strconv.FormatUint(tid, 10))
		}
		removed = append(removed, removedRecord{tid: tid, count: n})
		res.ItemsRemoved += n
	}
	return res, nil
}

// GrantAssets idempotently grants currencies, items, and DropTable bundles to a PlayerActor.
// Supports both OverflowDeny (atomic capacity precheck) and OverflowFallbackMail (delivering
// overflow items via system mail with a deterministic idempotency key so nothing is lost).
func GrantAssets(ctx context.Context, p iface.IPlayer, txID string, bundle AssetBundle, opts AssetGrantOptions) (*AssetGrantResult, error) {
	if p == nil {
		return nil, errcode.ErrAssetInvalidBundle.WithParams("nil_player")
	}
	bagMod := giface.GetMust[iface.IBag](p)
	walletMod := giface.GetMust[iface.IWallet](p)

	if txID != "" && bagMod.HasGrantTx(txID) {
		return &AssetGrantResult{Deduplicated: true}, nil
	}

	gold, gems, items, err := ExpandAssetBundle(bundle)
	if err != nil {
		return nil, err
	}

	// Ensure every item has a valid 63-bit Snowflake UID and exists in catalog before any mutation.
	prepared := make([]iface.BagItem, 0, len(items))
	for _, it := range items {
		if _, ok := bagMod.Template(it.TemplateID); !ok {
			return nil, errcode.ErrAssetInvalidBundle.WithParams(strconv.FormatUint(it.TemplateID, 10))
		}
		if it.UID <= 0 {
			it.UID = idgen.NextItemUID()
		}
		prepared = append(prepared, it)
	}

	if opts.Policy == OverflowDeny && len(prepared) > 0 {
		if err := bagMod.CanAddBatch(prepared); err != nil {
			return nil, errcode.ErrAssetBagFullOverflowDeny
		}
	}

	res := &AssetGrantResult{}
	if gold > 0 {
		tx := ""
		if txID != "" {
			tx = txID + txSuffixGold
		}
		if _, err := walletMod.Credit(tx, iface.CurrencyGold, gold); err != nil {
			return nil, err
		}
		res.GoldCredited = gold
	}
	if gems > 0 {
		tx := ""
		if txID != "" {
			tx = txID + txSuffixGems
		}
		if _, err := walletMod.Credit(tx, iface.CurrencyGems, gems); err != nil {
			return nil, err
		}
		res.GemsCredited = gems
	}

	for _, it := range prepared {
		err := bagMod.AddItem(it)
		if err == nil {
			res.BagItems = append(res.BagItems, it)
			continue
		}
		if opts.Policy == OverflowFallbackMail && errors.Is(err, iface.ErrBagFull) {
			res.OverflowItems = append(res.OverflowItems, it)
			continue
		}
		return res, err
	}

	if len(res.OverflowItems) > 0 {
		if opts.Mail == nil {
			return res, errcode.ErrAssetBagFullOverflowDeny
		}
		mailID, mailErr := sendOverflowMail(ctx, p, txID, res.OverflowItems, opts)
		if mailErr != nil {
			return res, mailErr
		}
		res.OverflowMailID = mailID
	}

	if txID != "" {
		bagMod.MarkGrantTx(txID)
	}
	return res, nil
}

func sendOverflowMail(ctx context.Context, p iface.IPlayer, txID string, items []iface.BagItem, opts AssetGrantOptions) (uint64, error) {
	sender := defaultOverflowSender
	title := strings.TrimSpace(opts.MailTitle)
	content := strings.TrimSpace(opts.MailContent)

	tplID := opts.MailTemplateID
	if tbl := table.Get(); tbl != nil {
		if tplID == 0 && tbl.ConstTable != nil {
			tplID = uint64(tbl.ConstTable.GetInt64(table.ConstOverflowMailTemplateID, 0))
		}
		if tplID > 0 && tbl.MailTable != nil {
			if tpl := tbl.MailTable.GetById(tplID); tpl != nil {
				if tpl.GetSender() != "" {
					sender = tpl.GetSender()
				}
				if title == "" {
					title = tpl.GetTitle()
				}
				if content == "" {
					content = tpl.GetContent()
				}
			}
		}
	}
	if title == "" {
		title = defaultOverflowTitle
	}
	if content == "" {
		content = defaultOverflowContent
	}

	att := make([]MailAttachmentItem, 0, len(items))
	for _, it := range items {
		att = append(att, MailAttachmentItem{
			TemplateID: it.TemplateID,
			Count:      it.Count,
		})
	}
	idemp := ""
	if txID != "" {
		idemp = assetOverflowIdempPref + txID
	}
	rec, err := opts.Mail.SendSystemMail(ctx, &MailRecord{
		ToUID:          uint64(p.CharID()),
		FromName:       sender,
		TemplateID:     tplID,
		Title:          title,
		Content:        content,
		Items:          att,
		IdempotencyKey: idemp,
	})
	if err != nil {
		return 0, err
	}
	return rec.ID, nil
}
