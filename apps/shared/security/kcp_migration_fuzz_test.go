package security

import "testing"

// FuzzParseMigrationHeaderAndReplay 对 KCP 无感连接迁移的报文解包与 64 位防重放窗口执行模糊测试，
// 确保畸形 UDP 报文绝不 panic 且合法封包往返一致。
func FuzzParseMigrationHeaderAndReplay(f *testing.F) {
	key := []byte("0123456789abcdef0123456789abcdef")
	valid := SealMigrationPacket(42, 7, key, []byte("hello-kcp"))
	f.Add(valid, uint64(42), uint64(7))
	f.Add([]byte{}, uint64(0), uint64(0))
	f.Add([]byte{1, 2, 3, 4, 5}, uint64(1), uint64(64))

	f.Fuzz(func(t *testing.T, raw []byte, sid uint64, seq uint64) {
		if len(raw) > 8192 {
			return
		}
		_, _, _, _, _ = ParseMigrationHeader(raw)

		if seq > 0 && len(raw) <= 1024 {
			sealed := SealMigrationPacket(sid, seq, key, raw)
			gotSID, gotSeq, _, gotPayload, err := ParseMigrationHeader(sealed)
			if err != nil {
				t.Fatalf("ParseMigrationHeader failed on freshly sealed packet: %v", err)
			}
			if gotSID != sid || gotSeq != seq || len(gotPayload) != len(raw) {
				t.Fatalf("round-trip mismatch: sid=%d/%d seq=%d/%d len=%d/%d", gotSID, sid, gotSeq, seq, len(gotPayload), len(raw))
			}
		}

		var w slidingReplayWindow
		_ = w.accept(seq)
		if seq > 0 && w.accept(seq) {
			t.Fatalf("replay window accepted duplicate seq=%d", seq)
		}
	})
}
