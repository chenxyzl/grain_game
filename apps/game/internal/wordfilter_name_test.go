package internal

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestI04CharacterNameWordFilterUniquenessAndPlayerMailMasking(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCharacterStore()
	svc := NewAccountService(store, nil)

	// 1. Sensitive character name (with obfuscation & full-width) is blocked with CodeCharNameSensitive.
	repBad := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 201,
		ServerId:  "s1",
		Req:       &ret.ReqPack{Sn: 1, RpcId: int32(ret.Rpc_CreateCharacter), Data: mustMarshal(t, &ret.CreateCharacter_Request{Name: "Ｇ.Ｍ_Admin", RequestId: "r-bad"})},
	})
	if repBad.Reply.Code != errcode.CodeCharNameSensitive {
		t.Fatalf("expected CodeCharNameSensitive (%d), got %+v", errcode.CodeCharNameSensitive, repBad.Reply)
	}

	// 2. First creation succeeds; case/full-width duplicate by another account returns CodeCharNameTaken.
	repOK := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 201,
		ServerId:  "s1",
		Req:       &ret.ReqPack{Sn: 2, RpcId: int32(ret.Rpc_CreateCharacter), Data: mustMarshal(t, &ret.CreateCharacter_Request{Name: "SilverBlade", RequestId: "r-ok"})},
	})
	if repOK.Reply.Code != 0 {
		t.Fatalf("expected first CreateCharacter to succeed, got %+v", repOK.Reply)
	}
	repDup := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 202,
		ServerId:  "s1",
		Req:       &ret.ReqPack{Sn: 3, RpcId: int32(ret.Rpc_CreateCharacter), Data: mustMarshal(t, &ret.CreateCharacter_Request{Name: "ｓｉｌｖｅｒblade", RequestId: "r-dup"})},
	})
	if repDup.Reply.Code != errcode.CodeCharNameTaken {
		t.Fatalf("expected CodeCharNameTaken (%d), got %+v", errcode.CodeCharNameTaken, repDup.Reply)
	}

	// 3. Soft-deleting the original character releases the name for reuse.
	chars, err := store.ListByAccount(ctx, 201, "s1")
	if err != nil || len(chars) != 1 {
		t.Fatalf("expected 1 character, got %d err=%v", len(chars), err)
	}
	if _, err := store.SoftDelete(ctx, 0, time.Now().UTC()); err == nil {
		t.Fatal("expected SoftDelete(0) error")
	}
	if _, err := store.SoftDelete(ctx, identity.CharacterID(chars[0].GetId()), time.Now().UTC()); err != nil {
		t.Fatalf("SoftDelete failed: %v", err)
	}
	if _, err := store.Create(ctx, 202, "s1", "silverblade", "r-reuse"); err != nil {
		t.Fatalf("expected soft-deleted character name to be reusable, got %v", err)
	}

	// 4. Player-to-player mail masks sensitive words in title and content.
	mailStore := NewMemoryMailStore()
	mailSvc := NewMailService(mailStore, MailServiceOptions{})
	sender := newBoundTestPlayer(301, "MailSender", 1, false)
	rec, err := mailSvc.SendPlayerMail(
		ctx,
		301,
		"MailSender",
		302,
		"Free cheat-tool!",
		"Download bad_word here",
		0,
		"req-mail-mask",
		giface.GetMust[iface.IWallet](sender),
		giface.GetMust[iface.IMails](sender),
	)
	if err != nil {
		t.Fatalf("SendPlayerMail failed: %v", err)
	}
	if strings.Contains(strings.ToLower(rec.Title), "cheat") || strings.Contains(strings.ToLower(rec.Content), "bad") {
		t.Fatalf("expected player mail title/content masked, got title=%q content=%q", rec.Title, rec.Content)
	}
	if !errors.Is(errcode.ErrCharNameTaken.WithParams("SilverBlade"), errcode.ErrCharNameTaken) {
		t.Fatal("ErrCharNameTaken errors.Is check failed")
	}
}
