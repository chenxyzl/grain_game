package scene

import (
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"testing"
	"time"
)

func TestSmallWorldBounds(t *testing.T) {
	t.Setenv("GRAIN_SMALL_WORLD", "1")
	s := New()
	s.policy = policyFromEnv(128)
	now := time.Now()
	r := &pbi.SceneMove{Uid: 1, Revision: 1, SpeedCm: 800, Input: &ret.Move_Request{}}
	for i := range 34 {
		out, err := s.move(r, now)
		if err != nil || out.WorldHalfCm != 6400 || out.Blocked != (i == 33) || out.X != int32(-200*min(i, 32)) {
			t.Fatal(i, out, err)
		}
		now = now.Add(time.Second)
		r.Input.Dx = -200
	}
}
