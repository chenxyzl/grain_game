package scene

import (
	"errors"
	"time"

	"grain_game/apps/shared/world"
)

var (
	ErrStaleRegionOwner = errors.New("stale region owner fencing epoch")
	ErrNodeUnavailable  = errors.New("target world node unavailable")
	ErrRegionNotOwned   = errors.New("region has no active owner")
)

// RegionAssignment records the single authoritative writer node and fencing epoch for a Region.
type RegionAssignment struct {
	Coord      world.Point
	NodeID     string
	OwnerEpoch uint64
	Hotspot    bool
	Migrating  bool
}

// RegionShardCoordinator manages dynamic Region placement across World nodes,
// hotspot isolation, scale-out/scale-in, and fenced single-writer handoffs.
// Owned serially by a single coordinator actor (lock-free).
type RegionShardCoordinator struct {
	nodes         map[string]bool // nodeID -> healthy
	assignments   map[world.Point]*RegionAssignment
	entityRegion  map[world.ID]world.Point
	lastCommitted map[world.Point]uint64
}

func NewRegionShardCoordinator(nodeIDs ...string) *RegionShardCoordinator {
	c := &RegionShardCoordinator{
		nodes:         make(map[string]bool, len(nodeIDs)),
		assignments:   make(map[world.Point]*RegionAssignment),
		entityRegion:  make(map[world.ID]world.Point),
		lastCommitted: make(map[world.Point]uint64),
	}
	for _, id := range nodeIDs {
		c.nodes[id] = true
	}
	return c
}

func (c *RegionShardCoordinator) SetNodeHealthy(nodeID string, healthy bool) {
	c.nodes[nodeID] = healthy
}

func (c *RegionShardCoordinator) Assign(coord world.Point, nodeID string) (*RegionAssignment, error) {
	if !c.nodes[nodeID] {
		return nil, ErrNodeUnavailable
	}
	cur := c.assignments[coord]
	var epoch uint64 = 1
	if cur != nil {
		epoch = cur.OwnerEpoch + 1
	}
	a := &RegionAssignment{Coord: coord, NodeID: nodeID, OwnerEpoch: epoch}
	c.assignments[coord] = a
	cp := *a
	return &cp, nil
}

// MigrateRegion transfers authoritative ownership from current node to targetNode
// with a monotonically increasing fencing epoch.
func (c *RegionShardCoordinator) MigrateRegion(coord world.Point, targetNode string, hotspot bool, transferFn func(fromNode, toNode string, newEpoch uint64) error) (*RegionAssignment, error) {
	cur, ok := c.assignments[coord]
	if !ok {
		return nil, ErrRegionNotOwned
	}
	if !c.nodes[targetNode] {
		return nil, ErrNodeUnavailable
	}
	prevNode := cur.NodeID
	cur.Migrating = true
	nextEpoch := cur.OwnerEpoch + 1
	cur.OwnerEpoch = nextEpoch // Fence old writer immediately before transfer!

	if transferFn != nil {
		if err := transferFn(prevNode, targetNode, nextEpoch); err != nil {
			// Rollback cleanly to previous owner with a fresh fencing epoch
			cur.NodeID = prevNode
			cur.OwnerEpoch++
			cur.Migrating = false
			cp := *cur
			return &cp, err
		}
	}

	cur.NodeID = targetNode
	cur.Hotspot = hotspot
	cur.Migrating = false
	cp := *cur
	return &cp, nil
}

// CommitWrite verifies nodeID & fencing epoch before mutating entity location.
// Guarantees zero double-writes and zero ghost entities across Region migrations or node failures.
func (c *RegionShardCoordinator) CommitWrite(nodeID string, coord world.Point, epoch uint64, id world.ID) error {
	cur, ok := c.assignments[coord]
	if !ok {
		return ErrRegionNotOwned
	}
	if cur.Migrating || cur.NodeID != nodeID || epoch != cur.OwnerEpoch {
		return ErrStaleRegionOwner
	}
	if !c.nodes[nodeID] {
		return ErrNodeUnavailable
	}
	c.entityRegion[id] = coord
	c.lastCommitted[coord] = epoch
	return nil
}

// FailoverNode reassigns all Regions owned by a crashed node onto healthy nodes and returns recovery duration.
func (c *RegionShardCoordinator) FailoverNode(deadNode string) (reassigned int, elapsed time.Duration, err error) {
	start := time.Now()
	c.nodes[deadNode] = false
	var healthy []string
	for id, ok := range c.nodes {
		if ok {
			healthy = append(healthy, id)
		}
	}
	if len(healthy) == 0 {
		return 0, time.Since(start), ErrNodeUnavailable
	}
	idx := 0
	for _, a := range c.assignments {
		if a.NodeID == deadNode {
			a.NodeID = healthy[idx%len(healthy)]
			a.OwnerEpoch++
			a.Migrating = false
			idx++
			reassigned++
		}
	}
	return reassigned, time.Since(start), nil
}

func (c *RegionShardCoordinator) EntityCount() int {
	return len(c.entityRegion)
}

func (c *RegionShardCoordinator) Assignment(coord world.Point) (RegionAssignment, bool) {
	a, ok := c.assignments[coord]
	if !ok {
		return RegionAssignment{}, false
	}
	return *a, true
}
