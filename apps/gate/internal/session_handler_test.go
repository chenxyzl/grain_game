package internal

import (
	"strings"
	"testing"
)

func TestGuestIdentity(t *testing.T) {
	for _, key := range []string{"", "abc", strings.Repeat("z", 64)} {
		if guestID(key) != "" {
			t.Fatal("invalid guest key accepted")
		}
	}
	key := strings.Repeat("ab", 32)
	if guestID(key) == "" || guestID(key) != guestID(strings.ToUpper(key)) || guestID(key) == guestID(strings.Repeat("cd", 32)) {
		t.Fatal("unstable guest identity")
	}
}
