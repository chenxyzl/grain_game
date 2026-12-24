package world

import "time"

// PendingInput represents a client-predicted movement step awaiting server confirmation.
type PendingInput struct {
	Seq uint64
	Dx  int32
	Dy  int32
}

// MovePredictor 实现客户端移动本地预测与服务端权威位置校正（Reconcile）：
// 保留未确认输入序号序列，收到服务端 ack_seq 后丢弃已确认输入并重放未确认输入；若被阻挡或限入则立即吸附至权威坐标。
type MovePredictor struct {
	NextSeq   uint64
	AuthPos   Point
	PredPos   Point
	LastAck   uint64
	BoundHalf int32
	pending   []PendingInput
}

func NewMovePredictor(boundHalf int32) *MovePredictor {
	return &MovePredictor{BoundHalf: boundHalf}
}

// ApplyLocal queues a new movement input, updates PredPos immediately, and returns the assigned input_seq.
func (p *MovePredictor) ApplyLocal(dx, dy int32) PendingInput {
	p.NextSeq++
	in := PendingInput{Seq: p.NextSeq, Dx: dx, Dy: dy}
	p.pending = append(p.pending, in)
	p.PredPos = p.clamp(Point{X: p.PredPos.X + dx, Y: p.PredPos.Y + dy})
	return in
}

// Reconcile applies an authoritative server reply, discards acknowledged inputs,
// and replays remaining unacknowledged inputs. If blocked or entryDenied, pending
// predictions are cleared so the client snaps immediately to server authority.
func (p *MovePredictor) Reconcile(authX, authY int32, ackSeq uint64, blocked, entryDenied bool) Point {
	if ackSeq > 0 && ackSeq < p.LastAck {
		// Stale out-of-order server reply ignored.
		return p.PredPos
	}
	if ackSeq > p.LastAck {
		p.LastAck = ackSeq
	}
	p.AuthPos = Point{X: authX, Y: authY}
	if blocked || entryDenied {
		p.pending = p.pending[:0]
		p.PredPos = p.AuthPos
		return p.PredPos
	}
	kept := p.pending[:0]
	for _, in := range p.pending {
		if in.Seq > p.LastAck {
			kept = append(kept, in)
		}
	}
	p.pending = kept
	cur := p.AuthPos
	for _, in := range p.pending {
		cur = p.clamp(Point{X: cur.X + in.Dx, Y: cur.Y + in.Dy})
	}
	p.PredPos = cur
	return p.PredPos
}

func (p *MovePredictor) PendingCount() int { return len(p.pending) }

func (p *MovePredictor) clamp(pt Point) Point {
	if p.BoundHalf <= 0 {
		return pt
	}
	if pt.X < -p.BoundHalf {
		pt.X = -p.BoundHalf
	} else if pt.X > p.BoundHalf {
		pt.X = p.BoundHalf
	}
	if pt.Y < -p.BoundHalf {
		pt.Y = -p.BoundHalf
	} else if pt.Y > p.BoundHalf {
		pt.Y = p.BoundHalf
	}
	return pt
}

// TimedPos is a timestamped remote entity snapshot used for interpolation.
type TimedPos struct {
	At  time.Time
	Pos Point
}

// RemoteInterpolator smooths remote entity positions with a fixed render delay.
type RemoteInterpolator struct {
	Delay   time.Duration
	samples []TimedPos
}

func NewRemoteInterpolator(delay time.Duration) *RemoteInterpolator {
	if delay <= 0 {
		delay = 100 * time.Millisecond
	}
	return &RemoteInterpolator{Delay: delay}
}

func (r *RemoteInterpolator) Push(at time.Time, pos Point) {
	if n := len(r.samples); n > 0 && !at.After(r.samples[n-1].At) {
		r.samples[n-1] = TimedPos{At: at, Pos: pos}
		return
	}
	r.samples = append(r.samples, TimedPos{At: at, Pos: pos})
	if len(r.samples) > 16 {
		r.samples = r.samples[len(r.samples)-16:]
	}
}

// Sample returns the interpolated position at renderTime = now - Delay.
func (r *RemoteInterpolator) Sample(now time.Time) Point {
	if len(r.samples) == 0 {
		return Point{}
	}
	if len(r.samples) == 1 {
		return r.samples[0].Pos
	}
	target := now.Add(-r.Delay)
	if !target.After(r.samples[0].At) {
		return r.samples[0].Pos
	}
	last := r.samples[len(r.samples)-1]
	if !target.Before(last.At) {
		return last.Pos
	}
	for i := 0; i < len(r.samples)-1; i++ {
		a, b := r.samples[i], r.samples[i+1]
		if !target.Before(a.At) && !target.After(b.At) {
			span := b.At.Sub(a.At).Seconds()
			if span <= 0 {
				return b.Pos
			}
			t := target.Sub(a.At).Seconds() / span
			return Point{
				X: a.Pos.X + int32(float64(b.Pos.X-a.Pos.X)*t),
				Y: a.Pos.Y + int32(float64(b.Pos.Y-a.Pos.Y)*t),
			}
		}
	}
	return last.Pos
}
