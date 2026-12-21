package utils

import "testing"

func TestRWMap(t *testing.T) {
	m := NewRWMap[string, int]()
	if m.Len() != 0 {
		t.Fatalf("expected len 0, got %d", m.Len())
	}

	m.Set("a", 1)
	if v, ok := m.Get("a"); !ok || v != 1 {
		t.Fatalf("unexpected get: %v %v", v, ok)
	}

	created := 0
	v1 := m.GetOrCreate("b", func() int { created++; return 2 })
	v2 := m.GetOrCreate("b", func() int { created++; return 3 })
	if v1 != 2 || v2 != 2 || created != 1 {
		t.Fatalf("unexpected GetOrCreate: v1=%d v2=%d created=%d", v1, v2, created)
	}

	// All() 快照迭代期间允许安全删除
	for k := range m.All() {
		if k == "a" {
			m.Delete(k)
		}
	}
	if _, ok := m.Get("a"); ok || m.Len() != 1 {
		t.Fatalf("expected only 'b' left, len=%d", m.Len())
	}
}
