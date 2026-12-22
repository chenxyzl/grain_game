package world

// Nearest keeps at most 32 entries in distance, ID and kind order.
type Nearest struct {
	ids       [32]ID
	distances [32]int64
	n         int
}

func (n *Nearest) Consider(id ID, origin, pos Point) {
	dx, dy := int64(pos.X)-int64(origin.X), int64(pos.Y)-int64(origin.Y)
	if dx > 1000 || dx < -1000 || dy > 1000 || dy < -1000 {
		return
	}
	d := dx*dx + dy*dy
	if d > 1000000 {
		return
	}
	lo, hi := 0, n.n
	for lo < hi {
		i := (lo + hi) / 2
		other := n.ids[i]
		if d < n.distances[i] || d == n.distances[i] && (id.Number < other.Number || id.Number == other.Number && !id.NPC && other.NPC) {
			hi = i
		} else {
			lo = i + 1
		}
	}
	if lo == 32 {
		return
	}
	n.n = min(32, n.n+1)
	copy(n.ids[lo+1:n.n], n.ids[lo:n.n-1])
	copy(n.distances[lo+1:n.n], n.distances[lo:n.n-1])
	n.ids[lo] = id
	n.distances[lo] = d
}
func (n *Nearest) IDs() []ID { return n.ids[:n.n] }
