package internal

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strconv"
)

// Demo guest identity: the client keeps its random 32-byte key between logins.
func guestID(key string) string {
	b, err := hex.DecodeString(key)
	if err != nil || len(b) != 32 {
		return ""
	}
	hash := sha256.Sum256(b)
	return strconv.FormatUint(binary.BigEndian.Uint64(hash[:8])>>1, 10)
}
