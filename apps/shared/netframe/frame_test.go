package netframe

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

func TestLengthPrefixedConnFramingOversizeAndConcurrency(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	p1 := NewLengthPrefixedConn(c1, "tcp")
	p2 := NewLengthPrefixedConn(c2, "tcp")

	// Concurrent writes must not interleave bytes on the wire
	const count = 32
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range count {
			payload := bytes.Repeat([]byte{byte('a' + i%26)}, 64+i)
			if err := p1.WritePacket(payload, time.Now().Add(2*time.Second)); err != nil {
				t.Errorf("write %d: %v", i, err)
			}
		}
	}()
	for i := range count {
		got, err := p2.ReadPacket(time.Now().Add(2*time.Second), DefaultMaxPacketBytes)
		if err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
		want := bytes.Repeat([]byte{byte('a' + i%26)}, 64+i)
		if !bytes.Equal(got, want) {
			t.Fatalf("frame %d corrupted: len=%d want=%d", i, len(got), len(want))
		}
	}
	wg.Wait()

	// Oversized length header is rejected immediately
	c3, c4 := net.Pipe()
	defer c3.Close()
	defer c4.Close()
	p4 := NewLengthPrefixedConn(c4, "tcp")
	go func() {
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], DefaultMaxPacketBytes+1)
		_, _ = c3.Write(hdr[:])
	}()
	if _, err := p4.ReadPacket(time.Now().Add(time.Second), DefaultMaxPacketBytes); !errors.Is(err, ErrPacketTooLarge) {
		t.Fatalf("expected ErrPacketTooLarge, got %v", err)
	}
}
