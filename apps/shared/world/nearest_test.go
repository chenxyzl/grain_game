package world

import "testing"

func TestNearestBound(t *testing.T) {
	var n Nearest
	for i := 99; i >= 0; i-- {
		n.Consider(ID{Number: uint64(i)}, Point{}, Point{X: 1000})
	}
	n.Consider(ID{Number: 100}, Point{}, Point{X: 1001})
	n.Consider(ID{Number: 101}, Point{}, Point{})
	if len(n.IDs()) != 32 || n.IDs()[0].Number != 101 || n.IDs()[31].Number != 30 {
		t.Fatal(n.IDs())
	}
}
