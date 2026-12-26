package main

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chenxyzl/aconn"
	"google.golang.org/protobuf/proto"
	"grain_game/proto/gen/ret"
)

type runStats struct {
	joined, failed, blocked, pushes, crossed, unavailable, recovered int
	costs                                                            []time.Duration
}

func gameplay(url string, n, steps int) {
	if n < 1 || n > 10000 || steps < 1 || steps > 10000 || steps*n > 10000000 {
		log.Fatal("invalid workload")
	}
	hosts := strings.Split(url, ",")
	results := make([]runStats, n)
	var wg sync.WaitGroup
	start := time.Now()
	for i := range n {
		wg.Go(func() {
			if err := results[i].play(hosts[i%len(hosts)], i, steps); err != nil {
				results[i].failed++
				if i < 3 {
					log.Print(err)
				}
			}
		})
	}
	wg.Wait()
	var total runStats
	for _, r := range results {
		total.joined += r.joined
		total.failed += r.failed
		total.blocked += r.blocked
		total.pushes += r.pushes
		total.crossed += r.crossed
		total.unavailable += r.unavailable
		total.recovered += r.recovered
		total.costs = append(total.costs, r.costs...)
	}
	fmt.Printf("players=%d joined=%d failed=%d moves=%d blocked=%d crossings=%d pushes=%d unavailable=%d recovered=%d elapsed=%s\n", n, total.joined, total.failed, len(total.costs), total.blocked, total.crossed, total.pushes, total.unavailable, total.recovered, time.Since(start))
	if k := len(total.costs); k > 0 {
		sort.Slice(total.costs, func(i, j int) bool { return total.costs[i] < total.costs[j] })
		fmt.Printf("move p50=%s p95=%s p99=%s\n", total.costs[k/2], total.costs[k*95/100], total.costs[k*99/100])
	}
	if total.failed != 0 {
		log.Fatal("incomplete gameplay run")
	}
}

func gameplayFormal(base formalOptions, n, steps int) {
	if n < 1 || n > 10000 || steps < 1 || steps > 10000 || steps*n > 10000000 {
		log.Fatal("invalid workload")
	}
	hosts := strings.Split(base.GateURL, ",")
	results := make([]runStats, n)
	var wg sync.WaitGroup
	// Bound concurrent Argon2id Auth register/login bursts so Auth anti-bruteforce hashing
	// does not starve HTTP WriteTimeout during single-host load tests; once connected, all n
	// players move and receive AOI pushes simultaneously.
	loginSem := make(chan struct{}, 6)
	var loggedErrors atomic.Int32
	start := time.Now()
	for i := range n {
		wg.Go(func() {
			opt := base
			opt.Username = ""
			opt.Password = ""
			opt.CharName = ""
			if len(hosts) > 0 && hosts[i%len(hosts)] != "" {
				opt.GateURL = hosts[i%len(hosts)]
			}
			if err := results[i].playFormal(opt, i, steps, loginSem); err != nil {
				results[i].failed++
				if loggedErrors.Add(1) <= 5 {
					log.Printf("robot[%d]: %v", i, err)
				}
			}
		})
	}
	wg.Wait()
	var total runStats
	for _, r := range results {
		total.joined += r.joined
		total.failed += r.failed
		total.blocked += r.blocked
		total.pushes += r.pushes
		total.crossed += r.crossed
		total.unavailable += r.unavailable
		total.recovered += r.recovered
		total.costs = append(total.costs, r.costs...)
	}
	fmt.Printf("formal players=%d joined=%d failed=%d moves=%d blocked=%d crossings=%d pushes=%d unavailable=%d recovered=%d elapsed=%s\n", n, total.joined, total.failed, len(total.costs), total.blocked, total.crossed, total.pushes, total.unavailable, total.recovered, time.Since(start))
	if k := len(total.costs); k > 0 {
		sort.Slice(total.costs, func(i, j int) bool { return total.costs[i] < total.costs[j] })
		fmt.Printf("move p50=%s p95=%s p99=%s\n", total.costs[k/2], total.costs[k*95/100], total.costs[k*99/100])
	}
	if total.failed != 0 {
		log.Fatal("incomplete formal gameplay run")
	}
}

func (s *runStats) playFormal(opt formalOptions, index, steps int, loginSem chan struct{}) error {
	loginSem <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	fc, err := connectFormal(ctx, opt)
	cancel()
	<-loginSem
	if err != nil {
		return err
	}
	defer func() {
		_ = fc.call(ret.Rpc_LeaveWorld, new(ret.LeaveWorld_Reply), &ret.LeaveWorld_Request{})
		_ = fc.Close()
	}()
	s.joined++
	if err := fc.call(ret.Rpc_WatchArea, new(ret.WatchArea_Reply), &ret.WatchArea_Request{Enabled: true}); err != nil {
		return fmt.Errorf("subscribe failed: %w", err)
	}
	state := fc.spawn
	for i := range steps {
		time.Sleep(100 * time.Millisecond)
		d := int32(-40)
		if i/8%2 == 1 {
			d = 40
		}
		move := &ret.Move_Request{Dy: d}
		if index%4 == 0 {
			move = &ret.Move_Request{Dx: d}
		}
		start := time.Now()
		next := new(ret.Move_Reply)
		if err := fc.call(ret.Rpc_Move, next, move); err != nil {
			if strings.Contains(err.Error(), "code=503") {
				s.unavailable++
				s.recovered = 0
				continue
			}
			return err
		}
		if s.unavailable > 0 {
			s.recovered = 1
		}
		if next.Epoch > state.Epoch {
			s.crossed++
		}
		if next.Blocked {
			s.blocked++
		}
		state = next
		s.costs = append(s.costs, time.Since(start))
	}
	s.pushes = int(fc.seq)
	if len(s.costs) == 0 || s.pushes == 0 {
		return fmt.Errorf("no movement or AOI baseline")
	}
	return nil
}
func (s *runStats) play(host string, index, steps int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	c, err := aconn.DialWS(ctx, host+"?token="+randomHex(32))
	if err != nil {
		return fmt.Errorf("connect failed")
	}
	defer c.Close()
	var sn, seq uint64
	call := func(id ret.Rpc_Id, in proto.Message) (*ret.ReplyPack, error) {
		sn++
		data, err := proto.Marshal(in)
		if err != nil {
			return nil, err
		}
		packet, err := proto.Marshal(&ret.ReqPack{Sn: sn, RpcId: int32(id), Data: data})
		deadline := time.Now().Add(12 * time.Second)
		if err != nil || c.WritePacket(packet, deadline) != nil {
			return nil, fmt.Errorf("send failed")
		}
		return s.read(c, deadline, sn, &seq, id)
	}
	var state ret.Move_Reply
	r, err := call(ret.Rpc_Move, &ret.Move_Request{})
	if err != nil || r.Code != 0 || proto.Unmarshal(r.Data, &state) != nil {
		return fmt.Errorf("join failed")
	}
	s.joined++
	r, err = call(ret.Rpc_WatchArea, &ret.WatchArea_Request{Enabled: true})
	if err != nil || r.Code != 0 {
		return fmt.Errorf("subscribe failed")
	}
	for i := range steps {
		time.Sleep(100 * time.Millisecond)
		d := int32(-40)
		if i/8%2 == 1 {
			d = 40
		}
		move := &ret.Move_Request{Dy: d}
		if index%4 == 0 {
			move = &ret.Move_Request{Dx: d}
		}
		start := time.Now()
		r, err = call(ret.Rpc_Move, move)
		if err != nil {
			return err
		}
		if r.Code == 503 {
			s.unavailable++
			s.recovered = 0
			continue
		}
		if s.unavailable > 0 {
			s.recovered = 1
		}
		old := state.Epoch
		if r.Code != 0 || proto.Unmarshal(r.Data, &state) != nil {
			return fmt.Errorf("move failed")
		}
		if state.Epoch > old {
			s.crossed++
		}
		if state.Blocked {
			s.blocked++
		}
		s.costs = append(s.costs, time.Since(start))
	}
	if len(s.costs) == 0 || s.pushes == 0 {
		return fmt.Errorf("no movement or AOI baseline")
	}
	return nil
}
func (s *runStats) read(c *aconn.ClientConn, deadline time.Time, sn uint64, seq *uint64, id ret.Rpc_Id) (*ret.ReplyPack, error) {
	for {
		data, err := c.ReadPacket(deadline, aconn.DefaultMaxPacketSize)
		if err != nil {
			return nil, err
		}
		r := new(ret.ReplyPack)
		if proto.Unmarshal(data, r) != nil {
			return nil, fmt.Errorf("invalid packet")
		}
		if r.Sn == 0 && r.RpcId == int32(ret.Rpc_AreaDelta) {
			d := new(ret.AreaDelta)
			if proto.Unmarshal(r.Data, d) != nil || d.Sequence != *seq+1 || d.Initial != (*seq == 0) {
				return nil, fmt.Errorf("AOI sequence gap")
			}
			*seq = d.Sequence
			s.pushes++
			continue
		}
		if r.Sn != sn || r.RpcId != int32(id) {
			return nil, fmt.Errorf("mismatched reply")
		}
		return r, nil
	}
}
