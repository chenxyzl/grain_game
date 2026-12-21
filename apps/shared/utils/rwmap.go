package utils

import (
	"iter"
	"sync"
)

// RWMap 是基于读写锁的泛型并发安全 map。
type RWMap[K comparable, V any] struct {
	mu sync.RWMutex
	m  map[K]V
}

func NewRWMap[K comparable, V any]() *RWMap[K, V] {
	return &RWMap[K, V]{
		m: make(map[K]V),
	}
}

func (rm *RWMap[K, V]) Get(key K) (V, bool) {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	val, ok := rm.m[key]
	return val, ok
}

func (rm *RWMap[K, V]) Set(key K, value V) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if rm.m == nil {
		rm.m = make(map[K]V)
	}
	rm.m[key] = value
}

// GetOrCreate 在写锁保护下原子获取或创建键值，create 回调内不要再调用 rm 的方法。
func (rm *RWMap[K, V]) GetOrCreate(key K, create func() V) V {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if rm.m == nil {
		rm.m = make(map[K]V)
	}
	if val, ok := rm.m[key]; ok {
		return val
	}
	val := create()
	rm.m[key] = val
	return val
}

func (rm *RWMap[K, V]) Delete(key K) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	delete(rm.m, key)
}

func (rm *RWMap[K, V]) Len() int {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	return len(rm.m)
}

// Range 在读锁保护下遍历所有元素，f 返回 false 时终止遍历。
func (rm *RWMap[K, V]) Range(f func(key K, value V) bool) {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	for k, v := range rm.m {
		if !f(k, v) {
			break
		}
	}
}

// All 返回快照迭代器，迭代期间不持有锁，可安全回调 map 写操作。
func (rm *RWMap[K, V]) All() iter.Seq2[K, V] {
	rm.mu.RLock()
	type entry struct {
		k K
		v V
	}
	entries := make([]entry, 0, len(rm.m))
	for k, v := range rm.m {
		entries = append(entries, entry{k: k, v: v})
	}
	rm.mu.RUnlock()
	return func(yield func(K, V) bool) {
		for _, e := range entries {
			if !yield(e.k, e.v) {
				return
			}
		}
	}
}
