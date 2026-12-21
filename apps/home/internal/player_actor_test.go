package internal

import (
	"grain_game/apps/home/internal/iface"
	"grain_game/apps/shared/giface"
	"testing"
)

func TestNewPlayerModules(t *testing.T) {
	p := NewPlayer()

	baseMod, ok := p.GetModule[iface.IBase]()
	if !ok || baseMod == nil {
		t.Fatal("expected IBase registered")
	}
	bagMod, ok := p.GetModule[iface.IBag]()
	if !ok || bagMod == nil {
		t.Fatal("expected IBag registered")
	}
	mailMod, ok := p.GetModule[iface.IMails]()
	if !ok || mailMod == nil {
		t.Fatal("expected IMails registered")
	}

	// 验证模块反向获取的实体是强类型 iface.IPlayer，且可通过 giface.Get 获取同实体其他模块
	if bagMod.GetEntity() != p {
		t.Fatal("expected bag module entity to be player")
	}
	if giface.GetMust[iface.IBag](mailMod.GetEntity()) != bagMod {
		t.Fatal("expected cross-module lookup to return same bag instance")
	}

	if got := len(p.Modules()); got != 3 {
		t.Fatalf("expected 3 modules, got %d", got)
	}
}
