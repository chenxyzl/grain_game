package redis_helper

import "testing"

func TestDialRequiresAddress(t *testing.T) {
	if _, err := Dial("", "", ""); err == nil {
		t.Fatal("expected error when address is empty")
	}
}
