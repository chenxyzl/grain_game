package internal

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strconv"

	"grain_game/apps/shared/identity"
)

// GenerateOpaqueToken produces 32 random bytes encoded with unpadded base64url.
func GenerateOpaqueToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// GenerateSessionID returns a non-secret public session identifier safe for logging.
func GenerateSessionID() (identity.SessionID, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return identity.SessionID("sess_" + hex.EncodeToString(raw[:])), nil
}

// GenerateAccountID allocates a random positive 63-bit account ID.
func GenerateAccountID() (identity.AccountID, error) {
	for range 4 {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return 0, err
		}
		id := identity.AccountID(binary.BigEndian.Uint64(raw[:]) >> 1)
		if id > 0 {
			return id, nil
		}
	}
	return 0, errors.New("account ID generation failed")
}

// ParseAccountID parses a positive int64 account identifier from path or header strings.
func ParseAccountID(raw string) (identity.AccountID, error) {
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return 0, errors.New("invalid account ID")
	}
	return identity.AccountID(v), nil
}
