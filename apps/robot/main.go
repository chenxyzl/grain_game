package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"github.com/chenxyzl/aconn"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/security"
	"grain_game/proto/gen/ret"
	"log"
	"os"
	"time"
)

func main() {
	endpoint := flag.String("url", "", "Gate websocket URL (default ws://127.0.0.1:8080/ws in guest mode, or auto from Auth)")
	transport := flag.String("transport", "ws", "formal Gate transport: ws | tcp | kcp")
	tcpAddr := flag.String("tcp-addr", "", "optional Gate TCP/TLS address override (e.g. tls://127.0.0.1:8445)")
	kcpAddr := flag.String("kcp-addr", "", "optional Gate KCP/UDP address override (e.g. 127.0.0.1:8446)")
	kcpKey := flag.String("kcp-key", "", "optional Gate KCP AES-256 pre-shared key (fallback: GRAIN_GATE_KCP_KEY)")
	authURL := flag.String("auth", "", "Auth HTTPS base URL for formal login/ticket flow")
	authCA := flag.String("auth-ca", "", "optional CA PEM file for Auth/Gate TLS")
	insecureTLS := flag.Bool("insecure-tls", false, "skip TLS verification for local self-signed certs")
	serverID := flag.String("server", "", "target server ID in formal Auth mode")
	username := flag.String("user", "", "formal account username (auto-generated if empty)")
	password := flag.String("pass", "", "formal account password (auto-generated if empty)")
	charName := flag.String("char", "", "character name to select or create")
	cross := flag.Bool("cross-node", false, "verify east-west round trip in an empty world")
	watch := flag.Bool("watch", false, "verify stationary AOI observer sees a patrolling NPC")
	cityCheck := flag.Bool("city-check", false, "verify layerless multi-city list & free teleportation")
	p6Check := flag.Bool("p6-check", false, "verify P5/P6 end-to-end combat action, sect dual-weapon, raid, forge and battlefield")
	kcpMigrate := flag.Bool("kcp-migrate", false, "verify QUIC-style KCP/UDP Wi-Fi->5G seamless address migration")
	connections := flag.Int("connections", 0, "run one Gate heartbeat burst")
	players := flag.Int("players", 0, "concurrent moving AOI subscribers")
	steps := flag.Int("steps", 40, "movement requests per player")
	ramp := flag.String("ramp", "", "comma-separated staged player counts (e.g. 16,64,256,1000)")
	flag.Parse()

	if *kcpMigrate {
		runKCPMigrateCheck(*kcpAddr, *kcpKey)
		return
	}

	guestURL := *endpoint
	if guestURL == "" {
		guestURL = "ws://127.0.0.1:8080/ws"
	}

	if *ramp != "" {
		stages, err := ParseRampStages(*ramp)
		if err != nil {
			log.Fatal(err)
		}
		for _, n := range stages {
			fmt.Printf("=== load stage players=%d steps=%d transport=%s ===\n", n, *steps, *transport)
			if *authURL != "" {
				gameplayFormal(formalOptions{
					AuthURL: *authURL, CACert: *authCA, InsecureTLS: *insecureTLS,
					ServerID: *serverID, Transport: *transport, GateURL: *endpoint,
					TCPAddr: *tcpAddr, KCPAddr: *kcpAddr, KCPKey: *kcpKey,
				}, n, *steps)
			} else {
				gameplay(guestURL, n, *steps)
			}
		}
		return
	}

	if *authURL != "" {
		opt := formalOptions{
			AuthURL:     *authURL,
			CACert:      *authCA,
			InsecureTLS: *insecureTLS,
			ServerID:    *serverID,
			Transport:   *transport,
			GateURL:     *endpoint,
			TCPAddr:     *tcpAddr,
			KCPAddr:     *kcpAddr,
			KCPKey:      *kcpKey,
			Username:    *username,
			Password:    *password,
			CharName:    *charName,
		}
		if *players != 0 {
			gameplayFormal(opt, *players, *steps)
			return
		}
		if *cityCheck {
			runFormalCityCheck(opt)
			return
		}
		if *p6Check {
			runFormalP6Check(opt)
			return
		}
		runFormal(opt, *cross, *watch)
		return
	}
	if *players != 0 {
		gameplay(guestURL, *players, *steps)
		return
	}
	if *connections != 0 {
		heartbeatLoad(guestURL, *connections)
		return
	}
	key := make([]byte, 32)
	rand.Read(key)
	if v := os.Getenv("GRAIN_ROBOT_KEY"); v != "" {
		b, err := hex.DecodeString(v)
		if err != nil || len(b) != 32 {
			log.Fatal("expected 32-byte hex guest key")
		}
		key = b
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := aconn.DialWS(ctx, guestURL+"?token="+hex.EncodeToString(key))
	if err != nil {
		log.Fatal("gate connection failed")
	}
	defer conn.Close()
	var sn uint64
	call := func(id ret.Rpc_Id, out proto.Message, input ...proto.Message) {
		var dataIn []byte
		if len(input) > 0 {
			var err error
			dataIn, err = proto.Marshal(input[0])
			if err != nil {
				log.Fatal(err)
			}
		}
		sn++
		req, err := proto.Marshal(&ret.ReqPack{Data: dataIn, Sn: sn, RpcId: int32(id)})
		deadline := time.Now().Add(12 * time.Second)
		if err != nil || conn.WritePacket(req, deadline) != nil {
			log.Fatal("send failed")
		}
		data, err := conn.ReadPacket(deadline, aconn.DefaultMaxPacketSize)
		reply := new(ret.ReplyPack)
		if err != nil || proto.Unmarshal(data, reply) != nil || reply.Sn != sn || reply.RpcId != int32(id) || reply.Code != 0 || proto.Unmarshal(reply.Data, out) != nil {
			log.Fatalf("%v failed code=%d", id, reply.Code)
		}
	}
	call(ret.Rpc_Heartbeat, new(ret.Heartbeat_Reply))
	avatar := new(ret.Move_Reply)
	call(ret.Rpc_Move, avatar)
	if avatar.Blocked || avatar.Radius == 0 || avatar.Epoch == 0 {
		log.Fatal("scene join failed")
	}
	if *watch {
		call(ret.Rpc_WatchArea, new(ret.WatchArea_Reply), &ret.WatchArea_Request{Enabled: true})
		verifyPatrol(conn)
		return
	}
	if *cross {
		if avatar.X != 0 {
			log.Fatal("expected empty spawn")
		}
		first := avatar.RegionNode
		initEpoch := avatar.Epoch
		// Walk past the E01 300cm hysteresis band into West (-360cm), then return past +300cm into East (+360cm).
		for _, dx := range []int32{-120, -120, -120} {
			time.Sleep(260 * time.Millisecond)
			call(ret.Rpc_Move, avatar, &ret.Move_Request{Dx: dx})
			if avatar.Blocked {
				log.Fatalf("migration west step blocked at x=%d", avatar.X)
			}
		}
		fmt.Printf("west node=%d epoch=%d x=%d\n", avatar.RegionNode, avatar.Epoch, avatar.X)
		if avatar.X != -360 || avatar.RegionNode == first || avatar.Epoch <= initEpoch {
			log.Fatal("migration to west failed")
		}
		westEpoch := avatar.Epoch
		for _, dx := range []int32{120, 120, 120, 120, 120, 120} {
			time.Sleep(260 * time.Millisecond)
			call(ret.Rpc_Move, avatar, &ret.Move_Request{Dx: dx})
			if avatar.Blocked {
				log.Fatalf("migration east step blocked at x=%d", avatar.X)
			}
		}
		fmt.Printf("east node=%d epoch=%d x=%d\n", avatar.RegionNode, avatar.Epoch, avatar.X)
		if avatar.X != 360 || avatar.RegionNode != first || avatar.Epoch <= westEpoch {
			log.Fatal("migration back to east failed")
		}
		return
	}
	info := new(ret.GetUserInfo_Reply)
	call(ret.Rpc_GetUserInfo, info)
	first, second := new(ret.CheckIn_Reply), new(ret.CheckIn_Reply)
	call(ret.Rpc_CheckIn, first)
	call(ret.Rpc_CheckIn, second)
	if first.Days == 0 || first.Days != second.Days || second.RankPending {
		log.Fatal("check-in or rank sync failed")
	}
	top := new(ret.GetRank_Reply)
	call(ret.Rpc_GetRank, top)
	if len(top.Entries) == 0 {
		log.Fatal("empty board")
	}
	fmt.Printf("uid=%d days=%d top=%v\n", info.Base.Uid, second.Days, top.Entries)
}

func runFormal(opt formalOptions, cross, watch bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	fc, err := connectFormal(ctx, opt)
	if err != nil {
		log.Fatalf("formal connect failed: %v", err)
	}
	defer func() {
		_ = fc.call(ret.Rpc_LeaveWorld, new(ret.LeaveWorld_Reply), &ret.LeaveWorld_Request{})
		_ = fc.Close()
	}()
	if err := fc.call(ret.Rpc_Heartbeat, new(ret.Heartbeat_Reply)); err != nil {
		log.Fatalf("heartbeat failed: %v", err)
	}
	avatar := fc.spawn
	if avatar == nil || avatar.Blocked || avatar.Radius == 0 || avatar.Epoch == 0 {
		log.Fatal("formal scene join failed")
	}
	if watch {
		if err := fc.call(ret.Rpc_WatchArea, new(ret.WatchArea_Reply), &ret.WatchArea_Request{Enabled: true}); err != nil {
			log.Fatalf("watch area failed: %v", err)
		}
		verifyPatrol(fc.conn)
		return
	}
	if cross {
		if avatar.X != 0 {
			log.Fatal("expected empty spawn")
		}
		first := avatar.RegionNode
		initEpoch := avatar.Epoch
		// Walk past the E01 300cm hysteresis band into West (-360cm), then return past +300cm into East (+360cm).
		for _, dx := range []int32{-120, -120, -120} {
			time.Sleep(260 * time.Millisecond)
			if err := fc.call(ret.Rpc_Move, avatar, &ret.Move_Request{Dx: dx}); err != nil {
				log.Fatalf("formal move failed: %v", err)
			}
			if avatar.Blocked {
				log.Fatalf("formal migration west blocked at x=%d", avatar.X)
			}
		}
		fmt.Printf("char=%d west node=%d epoch=%d x=%d\n", fc.character.CharacterId, avatar.RegionNode, avatar.Epoch, avatar.X)
		if avatar.X != -360 || avatar.RegionNode == first || avatar.Epoch <= initEpoch {
			log.Fatal("formal migration to west failed")
		}
		westEpoch := avatar.Epoch
		for _, dx := range []int32{120, 120, 120, 120, 120, 120} {
			time.Sleep(260 * time.Millisecond)
			if err := fc.call(ret.Rpc_Move, avatar, &ret.Move_Request{Dx: dx}); err != nil {
				log.Fatalf("formal move failed: %v", err)
			}
			if avatar.Blocked {
				log.Fatalf("formal migration east blocked at x=%d", avatar.X)
			}
		}
		fmt.Printf("char=%d east node=%d epoch=%d x=%d\n", fc.character.CharacterId, avatar.RegionNode, avatar.Epoch, avatar.X)
		if avatar.X != 360 || avatar.RegionNode != first || avatar.Epoch <= westEpoch {
			log.Fatal("formal migration back to east failed")
		}
		return
	}
	info := new(ret.GetUserInfo_Reply)
	if err := fc.call(ret.Rpc_GetUserInfo, info); err != nil {
		log.Fatalf("get user info failed: %v", err)
	}
	fmt.Printf("transport=%s account=%d char=%d name=%s\n", fc.conn.Transport(), fc.auth.AccountId, info.Base.Uid, info.Base.Name)
}

const (
	kcpMigrateProbeSessionID uint64 = 0x677261696E6D6967
	kcpMigrateWiFiPayload           = "wifi-probe"
	kcpMigrate5GPayload             = "5g-probe"
	kcpMigrateAckPrefix             = "mig-ok:"
)

func runKCPMigrateCheck(addr, key string) {
	if addr == "" {
		addr = "127.0.0.1:8447"
	}
	if key == "" {
		key = os.Getenv("GRAIN_GATE_KCP_KEY")
	}
	if key == "" {
		log.Fatal("kcp migration check requires -kcp-key or GRAIN_GATE_KCP_KEY")
	}
	cli, err := security.NewMigratingClientConn(addr, kcpMigrateProbeSessionID, []byte(key))
	if err != nil {
		log.Fatalf("kcp migrate dial failed: %v", err)
	}
	defer cli.Close()

	if err := cli.Send([]byte(kcpMigrateWiFiPayload)); err != nil {
		log.Fatalf("kcp wifi send failed: %v", err)
	}
	rep1, err := cli.Recv(2 * time.Second)
	if err != nil || string(rep1) != kcpMigrateAckPrefix+kcpMigrateWiFiPayload {
		log.Fatalf("kcp wifi recv mismatch: rep=%q err=%v", string(rep1), err)
	}

	oldLocal, newLocal, err := cli.MigrateSocket()
	if err != nil || oldLocal == newLocal {
		log.Fatalf("kcp socket migration failed: old=%s new=%s err=%v", oldLocal, newLocal, err)
	}
	if err := cli.Send([]byte(kcpMigrate5GPayload)); err != nil {
		log.Fatalf("kcp 5g send failed: %v", err)
	}
	rep2, err := cli.Recv(2 * time.Second)
	if err != nil || string(rep2) != kcpMigrateAckPrefix+kcpMigrate5GPayload {
		log.Fatalf("kcp 5g recv mismatch after migration: rep=%q err=%v", string(rep2), err)
	}
	fmt.Printf("KCP MIGRATE OK addr=%s old=%s new=%s\n", addr, oldLocal, newLocal)
}

func verifyPatrol(pkt *aconn.ClientConn) {
	deadline := time.Now().Add(10 * time.Second)
	for seq := uint64(1); ; seq++ {
		data, err := pkt.ReadPacket(deadline, aconn.DefaultMaxPacketSize)
		r := new(ret.ReplyPack)
		d := new(ret.AreaDelta)
		if err != nil || proto.Unmarshal(data, r) != nil || r.Sn != 0 || r.RpcId != int32(ret.Rpc_AreaDelta) || proto.Unmarshal(r.Data, d) != nil || d.Sequence != seq || d.Initial != (seq == 1) {
			log.Fatal("invalid or missing AOI push", err)
		}
		for _, v := range d.Updated {
			if v.Npc {
				fmt.Printf("NPC %d moved, AOI sequence %d\n", v.Id, seq)
				return
			}
		}
	}
}
