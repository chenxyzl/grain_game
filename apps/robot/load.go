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

// Open in bounded batches and hold the sockets until one simultaneous burst.
func heartbeatLoad(endpoint string, count int) {
	if count < 1 || count > 10000 {
		log.Fatal("connections must be 1..10000")
	}
	endpoints := strings.Split(endpoint, ",")
	conns := make([]*aconn.ClientConn, count)
	var wg sync.WaitGroup
	req, _ := proto.Marshal(&ret.ReqPack{Sn: 1, RpcId: int32(ret.Rpc_Heartbeat)})
	slots := make(chan struct{}, 128)
	var warm sync.WaitGroup
	ready := make(chan struct{})
	start := time.Now()

	for i := range count {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c, e := aconn.DialWS(ctx, endpoints[i%len(endpoints)]+"?token="+randomHex(32))
			if e == nil {
				conns[i] = c
				warm.Go(func() {
					tick := time.NewTicker(12 * time.Second)
					defer tick.Stop()
					for {
						select {
						case <-ready:
							return
						case <-tick.C:
							deadline := time.Now().Add(5 * time.Second)
							if c.WritePacket(req, deadline) != nil {
								return
							}
							if _, e := c.ReadPacket(deadline, aconn.DefaultMaxPacketSize); e != nil {
								return
							}
						}
					}
				})
			}
		})
	}
	wg.Wait()
	close(ready)
	warm.Wait()
	setup := time.Since(start)
	times := make([]time.Duration, count)
	var bytes atomic.Int64
	var opened int
	start = time.Now()
	for i, c := range conns {
		if c == nil {
			continue
		}
		opened++
		wg.Go(func() {
			defer c.Close()
			t := time.Now()
			deadline := t.Add(10 * time.Second)
			if c.WritePacket(req, deadline) != nil {
				return
			}
			data, err := c.ReadPacket(deadline, aconn.DefaultMaxPacketSize)
			r := new(ret.ReplyPack)
			if err != nil || proto.Unmarshal(data, r) != nil || r.Sn != 1 || r.RpcId != int32(ret.Rpc_Heartbeat) || r.Code != 0 {
				return
			}
			times[i] = time.Since(t)
			bytes.Add(int64(len(req) + len(data)))
		})
	}
	wg.Wait()
	elapsed := time.Since(start)
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	for len(times) > 0 && times[0] == 0 {
		times = times[1:]
	}
	fmt.Printf("requested=%d opened=%d ok=%d setup=%v burst=%v protobuf_bytes=%d\n", count, opened, len(times), setup, elapsed, bytes.Load())
	if len(times) > 0 {
		fmt.Printf("p50=%v p95=%v p99=%v\n", times[len(times)/2], times[len(times)*95/100], times[len(times)*99/100])
	}
	if len(times) != count {
		log.Fatal("incomplete heartbeat run")
	}
}
