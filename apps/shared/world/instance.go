package world

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	ErrMapNotFound      = errors.New("map template not found")
	ErrInstanceNotFound = errors.New("scene instance not found")
	ErrInstanceClosed   = errors.New("scene instance closed")
	ErrInstanceFull     = errors.New("scene instance full")
)

// RegionAddress uniquely identifies a Region across World, Scene instance, and grid coordinates.
type RegionAddress struct {
	WorldID string
	SceneID string
	Coord   Point
}

func (a RegionAddress) String() string {
	return fmt.Sprintf("%s:%s:%d:%d", a.WorldID, a.SceneID, a.Coord.X, a.Coord.Y)
}

// ParseRegionAddress parses both the instance-aware "world:scene:x:y" format and legacy "world-1-x-y".
func ParseRegionAddress(name string) (RegionAddress, error) {
	if parts := strings.Split(name, ":"); len(parts) == 4 && parts[0] != "" && parts[1] != "" {
		x, err1 := strconv.ParseInt(parts[2], 10, 32)
		y, err2 := strconv.ParseInt(parts[3], 10, 32)
		if err1 != nil || err2 != nil {
			return RegionAddress{}, errors.New("invalid region coordinates")
		}
		return RegionAddress{WorldID: parts[0], SceneID: parts[1], Coord: Point{X: int32(x), Y: int32(y)}}, nil
	}
	pt, err := ParseRegionName(name)
	if err != nil {
		return RegionAddress{}, err
	}
	return RegionAddress{WorldID: "world", SceneID: "1", Coord: pt}, nil
}

// MapTemplate defines reusable map geometry and capacity rules shared by Scene instances.
type MapTemplate struct {
	MapID      string
	Name       string
	HalfCm     int32
	MaxPlayers int
	IsInstance bool
	Statics    *StaticMap
}

// SceneInstance is a running isolated spatial instance of a MapTemplate.
type SceneInstance struct {
	WorldID string
	MapID   string
	SceneID string
	HalfCm  int32
	MaxCap  int
	Statics *StaticMap

	mu         sync.RWMutex
	grid       Grid
	entities   map[ID]*Entity
	subs       map[uint64]func()
	closed     bool
	createdAt  time.Time
	lastActive time.Time
}

func newSceneInstance(worldID string, tpl MapTemplate, sceneID string, now time.Time) *SceneInstance {
	return &SceneInstance{
		WorldID:    worldID,
		MapID:      tpl.MapID,
		SceneID:    sceneID,
		HalfCm:     tpl.HalfCm,
		MaxCap:     tpl.MaxPlayers,
		Statics:    tpl.Statics,
		grid:       make(Grid),
		entities:   make(map[ID]*Entity),
		subs:       make(map[uint64]func()),
		createdAt:  now,
		lastActive: now,
	}
}

func (s *SceneInstance) RegionAddr(p Point) RegionAddress {
	return RegionAddress{WorldID: s.WorldID, SceneID: s.SceneID, Coord: p.Region()}
}

func (s *SceneInstance) Enter(id ID, pos Point, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrInstanceClosed
	}
	if _, exists := s.entities[id]; !exists && !id.NPC && s.MaxCap > 0 && len(s.entities) >= s.MaxCap {
		return ErrInstanceFull
	}
	e := s.entities[id]
	if e == nil {
		e = &Entity{ID: id}
		s.entities[id] = e
	}
	s.grid.Place(e, pos)
	s.lastActive = now
	return nil
}

func (s *SceneInstance) Leave(id ID, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entities[id]; ok {
		s.grid.Remove(*e)
		delete(s.entities, id)
	}
	if cancel, ok := s.subs[id.Number]; ok {
		delete(s.subs, id.Number)
		if cancel != nil {
			cancel()
		}
	}
	s.lastActive = now
}

func (s *SceneInstance) Subscribe(viewer uint64, cancel func()) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrInstanceClosed
	}
	if prev, ok := s.subs[viewer]; ok && prev != nil {
		prev()
	}
	s.subs[viewer] = cancel
	return nil
}

func (s *SceneInstance) Unsubscribe(viewer uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, ok := s.subs[viewer]; ok {
		delete(s.subs, viewer)
		if prev != nil {
			prev()
		}
	}
}

func (s *SceneInstance) Nearby(viewer ID, radius int32) []Entity {
	s.mu.RLock()
	defer s.mu.RUnlock()
	self, ok := s.entities[viewer]
	if !ok {
		return nil
	}
	var near Nearest
	s.grid.Visit(self.Position, self.Position, radius, func(id ID) bool {
		if id != viewer {
			near.Consider(id, self.Position, s.entities[id].Position)
		}
		return true
	})
	out := make([]Entity, 0, len(near.IDs()))
	for _, id := range near.IDs() {
		out = append(out, *s.entities[id])
	}
	return out
}

func (s *SceneInstance) EntityCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.entities)
}

func (s *SceneInstance) SubscriberCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.subs)
}

func (s *SceneInstance) closeAll() {
	s.mu.Lock()
	s.closed = true
	cancels := make([]func(), 0, len(s.subs))
	for _, fn := range s.subs {
		if fn != nil {
			cancels = append(cancels, fn)
		}
	}
	s.subs = make(map[uint64]func())
	for _, e := range s.entities {
		s.grid.Remove(*e)
	}
	s.entities = make(map[ID]*Entity)
	s.mu.Unlock()

	for _, fn := range cancels {
		fn()
	}
}

// InstanceManager manages World -> Map -> Scene instances with isolation, switching, and recycling.
type InstanceManager struct {
	mu        sync.RWMutex
	maps      map[string]MapTemplate
	instances map[string]*SceneInstance // key: worldID + ":" + sceneID
	seq       atomic.Uint64
	now       func() time.Time
}

func NewInstanceManager(now func() time.Time) *InstanceManager {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &InstanceManager{
		maps:      make(map[string]MapTemplate),
		instances: make(map[string]*SceneInstance),
		now:       now,
	}
}

func (m *InstanceManager) RegisterMap(tpl MapTemplate) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.maps[tpl.MapID] = tpl
}

func instKey(worldID, sceneID string) string { return worldID + ":" + sceneID }

func (m *InstanceManager) CreateInstance(worldID, mapID, explicitSceneID string) (*SceneInstance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tpl, ok := m.maps[mapID]
	if !ok {
		return nil, ErrMapNotFound
	}
	sceneID := explicitSceneID
	if sceneID == "" {
		sceneID = fmt.Sprintf("inst_%d", m.seq.Add(1))
	}
	key := instKey(worldID, sceneID)
	if inst, exists := m.instances[key]; exists {
		return inst, nil
	}
	inst := newSceneInstance(worldID, tpl, sceneID, m.now())
	m.instances[key] = inst
	return inst, nil
}

func (m *InstanceManager) GetInstance(worldID, sceneID string) (*SceneInstance, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst, ok := m.instances[instKey(worldID, sceneID)]
	return inst, ok
}

func (m *InstanceManager) SwitchInstance(worldID string, id ID, fromSceneID, toSceneID string, spawn Point) error {
	m.mu.RLock()
	from := m.instances[instKey(worldID, fromSceneID)]
	to := m.instances[instKey(worldID, toSceneID)]
	m.mu.RUnlock()
	if to == nil {
		return ErrInstanceNotFound
	}
	now := m.now()
	if err := to.Enter(id, spawn, now); err != nil {
		return err
	}
	if from != nil && from != to {
		from.Leave(id, now)
	}
	return nil
}

func (m *InstanceManager) RecycleInstance(worldID, sceneID string) error {
	m.mu.Lock()
	key := instKey(worldID, sceneID)
	inst, ok := m.instances[key]
	if !ok {
		m.mu.Unlock()
		return ErrInstanceNotFound
	}
	delete(m.instances, key)
	m.mu.Unlock()
	inst.closeAll()
	return nil
}

func (m *InstanceManager) RecycleIdle(idleTTL time.Duration) []string {
	m.mu.Lock()
	now := m.now()
	var victims []*SceneInstance
	var ids []string
	for key, inst := range m.instances {
		tpl := m.maps[inst.MapID]
		if !tpl.IsInstance {
			continue
		}
		if inst.EntityCount() == 0 && now.Sub(inst.lastActive) >= idleTTL {
			victims = append(victims, inst)
			ids = append(ids, inst.SceneID)
			delete(m.instances, key)
		}
	}
	m.mu.Unlock()
	for _, v := range victims {
		v.closeAll()
	}
	return ids
}
