package scene

import (
	"fmt"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"sync"
	"testing"
	"time"
)

// Every entity submits one movement per frame. Spread them across interior
// regions at fixed density. This measures CPU cost without sockets or Grain RPC.
func BenchmarkInteriorFrame(b *testing.B) {
	for _, n := range []int{1000, 10000, -10000} {
		parallel := n < 0
		name := fmt.Sprint(n)
		if parallel {
			n = -n
			name = "10000Parallel"
		}
		b.Run(name, func(b *testing.B) {
			now := time.Unix(1000, 0)
			regions := make([]*regionActor, n/1000)
			inputs := make([]*pbi.SceneMove, n)
			for i := range n {
				j := i / 1000
				if regions[j] == nil {
					regions[j] = &regionActor{capacity: 128, bodies: make(map[world.ID]*pbi.SpatialBody)}
				}
				v := &pbi.SpatialBody{Uid: uint64(i + 1), X: int32(5000 + i%40*390), Y: int32(5000 + (i%1000)/40*600), Speed: 600, Epoch: 1, Revision: 1, Updated: now.UnixNano()}
				regions[j].bodies[identity(v)] = v
				inputs[i] = &pbi.SceneMove{Uid: v.Uid, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{Dx: 10}}
			}
			for _, r := range regions {
				r.spatial(now)
			}
			b.ReportAllocs()
			for b.Loop() {
				now = now.Add(framePeriod)
				step := func(j int) {
					for _, r := range inputs[j*1000 : (j+1)*1000] {
						r.Input.Dx = -r.Input.Dx
						v := regions[j].localStep(r, frameNumber(now), now)
						if v == nil || v.Blocked {
							b.Error("unexpected blocked move")
							return
						}
					}
				}
				var wg sync.WaitGroup
				for j := range regions {
					if parallel {
						wg.Go(func() { step(j) })
					} else {
						step(j)
					}
				}
				wg.Wait()

			}
		})
	}
}
