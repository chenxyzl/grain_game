package giface

import (
	"context"
	"errors"
	"grain_game/apps/shared/testkit"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"testing"
	"time"

	"github.com/chenxyzl/grain"
)

type iTestEntity interface {
	IEntity
	ID() uint64
}

type iTestBaseModule interface {
	IModule[iTestEntity]
	Tag() string
}

type iAlphaModule interface {
	iTestBaseModule
	Add(delta int) int
}

type iBetaModule interface {
	iTestBaseModule
	CallAlpha(delta int) int
}

type alphaModule struct {
	BaseModule[iTestEntity]
	sum int
}

func (m *alphaModule) Tag() string { return "alpha" }
func (m *alphaModule) Add(delta int) int {
	m.sum += delta
	return m.sum
}

type betaModule struct {
	BaseModule[iTestEntity]
}

func (m *betaModule) Tag() string { return "beta" }
func (m *betaModule) CallAlpha(delta int) int {
	return m.GetModuleMust[iAlphaModule]().Add(delta)
}

type testEntity struct {
	*BaseEntity[iTestEntity, iTestBaseModule]
	id uint64
}

func (e *testEntity) ID() uint64 { return e.id }

func newTestEntity(id uint64) *testEntity {
	e := &testEntity{id: id}
	e.BaseEntity = NewBaseEntity[iTestEntity, iTestBaseModule](e)
	return e
}

func TestEntityModules(t *testing.T) {
	entity := newTestEntity(1001)
	entity.RegisterModule[iAlphaModule](&alphaModule{})
	entity.RegisterModule[iBetaModule](&betaModule{})

	alpha, ok := entity.GetModule[iAlphaModule]()
	if !ok || alpha == nil {
		t.Fatal("expected alpha module")
	}
	if alpha.GetEntity().ID() != 1001 {
		t.Fatalf("unexpected entity id: %d", alpha.GetEntity().ID())
	}

	beta := entity.GetModuleMust[iBetaModule]()
	if got := beta.CallAlpha(7); got != 7 {
		t.Fatalf("expected 7, got %d", got)
	}

	// 接口侧泛型函数也能按类型获取
	fromIface := GetMust[iAlphaModule](entity)
	if got := fromIface.Add(5); got != 12 {
		t.Fatalf("expected 12, got %d", got)
	}

	// RangeModules 按注册顺序遍历
	var tags []string
	for m := range entity.RangeModules() {
		tags = append(tags, m.Tag())
	}
	if len(tags) != 2 || tags[0] != "alpha" || tags[1] != "beta" {
		t.Fatalf("unexpected module order: %v", tags)
	}
}

func TestGetMustMissingPanicsRetError(t *testing.T) {
	entity := newTestEntity(1)
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("expected panic")
		}
		if _, ok := r.(*ret.Error); !ok {
			t.Fatalf("expected *ret.Error, got %T", r)
		}
	}()
	_ = entity.GetModuleMust[iAlphaModule]()
}

func TestRouterHandleAndHandleAsk(t *testing.T) {
	sys := testkit.StartGrainSystem(t, testkit.NewTestAppName("giface"))
	ticked := make(chan struct{}, 1)

	ref, err := sys.Spawn(func() grain.Actor {
		entity := newTestEntity(9)
		entity.RegisterModule[iAlphaModule](&alphaModule{})
		alpha := entity.GetModuleMust[iAlphaModule]()

		entity.Handle(func(_ grain.Context, _ *pbi.Tick) {
			select {
			case ticked <- struct{}{}:
			default:
			}
		})

		// 模块直接通过 BaseModule 泛型方法向实体注册 Ask 处理器
		alpha.(*alphaModule).HandleAsk(func(_ grain.Context, req *pbi.PlayerFlush) (*pbi.PlayerFlushReply, error) {
			if req.GetCharacterId() <= 0 {
				return nil, errors.New("invalid character id")
			}
			return &pbi.PlayerFlushReply{Ok: true}, nil
		})
		return entity
	})
	if err != nil {
		t.Fatalf("spawn entity failed: %v", err)
	}

	ref.Tell(&pbi.Tick{})
	select {
	case <-ticked:
	case <-time.After(2 * time.Second):
		t.Fatal("expected tick handled")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	reply, err := grain.Ask[*pbi.PlayerFlushReply](ctx, ref, &pbi.PlayerFlush{CharacterId: 1001})
	if err != nil || reply == nil || !reply.Ok {
		t.Fatalf("expected flush reply, got reply=%v err=%v", reply, err)
	}

	_, err = grain.Ask[*pbi.PlayerFlushReply](ctx, ref, &pbi.PlayerFlush{})
	if err == nil {
		t.Fatal("expected error reply for invalid character id")
	}
}
