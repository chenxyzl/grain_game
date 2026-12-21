package giface

import (
	"errors"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"testing"

	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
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

type fakeContext struct {
	msg     proto.Message
	replied proto.Message
	err     error
}

func (c *fakeContext) Target() grain.ActorRef      { return nil }
func (c *fakeContext) Sender() grain.ActorRef      { return nil }
func (c *fakeContext) MessageID() uint64           { return 1 }
func (c *fakeContext) Message() proto.Message      { return c.msg }
func (c *fakeContext) Reply(message proto.Message) { c.replied = message }
func (c *fakeContext) ReplyError(err error)        { c.err = err }
func (c *fakeContext) Forward(grain.ActorRef)      {}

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
	entity := newTestEntity(9)
	entity.RegisterModule[iAlphaModule](&alphaModule{})
	alpha := entity.GetModuleMust[iAlphaModule]()

	ticked := false
	entity.Handle(func(_ grain.Context, _ *pbi.Tick) {
		ticked = true
	})

	// 模块直接通过 BaseModule 泛型方法向实体注册 Ask 处理器
	alpha.(*alphaModule).HandleAsk(func(_ grain.Context, req *pbi.SendMail_Request) (*pbi.SendMail_Reply, error) {
		if req.GetMail() == nil {
			return nil, errors.New("empty mail")
		}
		return &pbi.SendMail_Reply{}, nil
	})

	ctxTick := &fakeContext{msg: &pbi.Tick{}}
	if !entity.Dispatch(ctxTick) || !ticked {
		t.Fatal("expected tick handled")
	}

	ctxOk := &fakeContext{msg: &pbi.SendMail_Request{Mail: &pbi.MailTemplate{}}}
	if !entity.Dispatch(ctxOk) {
		t.Fatal("expected send mail request handled")
	}
	if _, ok := ctxOk.replied.(*pbi.SendMail_Reply); !ok || ctxOk.err != nil {
		t.Fatalf("unexpected reply=%v err=%v", ctxOk.replied, ctxOk.err)
	}

	ctxErr := &fakeContext{msg: &pbi.SendMail_Request{}}
	if !entity.Dispatch(ctxErr) {
		t.Fatal("expected error send mail request handled")
	}
	if ctxErr.err == nil || ctxErr.replied != nil {
		t.Fatalf("expected reply error, got reply=%v err=%v", ctxErr.replied, ctxErr.err)
	}

	if entity.Dispatch(&fakeContext{msg: &pbi.Offline_Notify{}}) {
		t.Fatal("unexpected dispatch for unregistered message")
	}
}
