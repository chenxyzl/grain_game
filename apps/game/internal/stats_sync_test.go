package internal

import (
	"context"
	"errors"
	"testing"
	"time"

	pbi "grain_game/proto/gen/inner"
)

func TestAttrSyncerRetryAndAvatarRebuildPull(t *testing.T) {
	syncer := NewAttrSyncer(9001, DefaultAttrProfile())
	if s := syncer.Snapshot(); s.Revision != 1 || s.MaxHp != 1000 {
		t.Fatalf("unexpected initial snapshot: %+v", s)
	}

	// Update stats -> revision 2
	p2 := DefaultAttrProfile()
	p2.MaxHP = 1500
	p2.Attack = 95
	p2.WeaponModel = 4
	snap2 := syncer.Update(p2)
	if snap2.Revision != 2 || snap2.MaxHp != 1500 {
		t.Fatalf("unexpected snap2: %+v", snap2)
	}

	// First push fails (transient network error), update happens mid-retry to rev 3, second push delivers rev 3 directly!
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
	if err != nil || rep == nil || rep.Revision != 3 || syncer.SyncedRevision() != 3 {
		t.Fatalf("sync retry failed: rep=%+v err=%v synced=%d", rep, err, syncer.SyncedRevision())
	}
	if len(seenRevs) != 2 || seenRevs[0] != 2 || seenRevs[1] != 3 {
		t.Fatalf("expected retry to jump to latest rev 3, saw %v", seenRevs)
	}

	// Full snapshot pull after Avatar rebuild returns rev 3 with latest stats
	pulled := syncer.Snapshot()
	if pulled.Revision != 3 || pulled.Attack != 120 || pulled.WeaponModel != 4 {
		t.Fatalf("unexpected rebuilt pull snapshot: %+v", pulled)
	}
}
