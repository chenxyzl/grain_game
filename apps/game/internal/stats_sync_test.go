package internal

import (
	"context"
	"errors"
	"testing"
	"time"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/giface"
	pbi "grain_game/proto/gen/inner"
)

func TestAttrSyncerRetryAndAvatarRebuildPull(t *testing.T) {
	p := newBoundTestPlayer(9001, "AttrHero", 1, true)
	syncer := giface.GetMust[iface.IAttr](p)
	initSnap := syncer.Snapshot()
	if initSnap.MaxHp != 1000 || initSnap.Uid != 9001 {
		t.Fatalf("unexpected initial snapshot: %+v", initSnap)
	}
	revStart := initSnap.Revision

	// Update stats -> revision increments by 1
	p2 := iface.DefaultAttrProfile()
	p2.MaxHP = 1500
	p2.Attack = 95
	p2.WeaponModel = 4
	snap2 := syncer.Update(p2)
	if snap2.Revision != revStart+1 || snap2.MaxHp != 1500 {
		t.Fatalf("unexpected snap2: %+v", snap2)
	}

	// First push fails (transient network error), update happens mid-retry to rev+2, second push delivers rev+2 directly!
	attempts := 0
	var seenRevs []uint64
	rep, err := syncer.SyncWithRetry(context.Background(), 3, time.Millisecond, func(_ context.Context, snap *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error) {
		attempts++
		seenRevs = append(seenRevs, snap.Revision)
		if attempts == 1 {
			p3 := p2
			p3.Attack = 120
			syncer.Update(p3)
			return nil, errors.New("avatar temporarily unavailable")
		}
		return &pbi.AttrSyncReply{Applied: true, Revision: snap.Revision, CurrentHp: 750}, nil
	})
	if err != nil || rep == nil || rep.Revision != revStart+2 || syncer.SyncedRevision() != revStart+2 {
		t.Fatalf("sync retry failed: rep=%+v err=%v synced=%d", rep, err, syncer.SyncedRevision())
	}
	if len(seenRevs) != 2 || seenRevs[0] != revStart+1 || seenRevs[1] != revStart+2 {
		t.Fatalf("expected retry to jump to latest rev, saw %v", seenRevs)
	}

	// Full snapshot pull after Avatar rebuild returns latest revision & stats
	pulled := syncer.Snapshot()
	if pulled.Revision != revStart+2 || pulled.Attack != 120 || pulled.WeaponModel != 4 {
		t.Fatalf("unexpected rebuilt pull snapshot: %+v", pulled)
	}
}
