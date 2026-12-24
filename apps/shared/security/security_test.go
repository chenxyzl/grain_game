package security

import (
	"testing"
)

func TestArgon2HashVerifyAndHelpers(t *testing.T) {
	params := Argon2Params{Memory: 8 * 1024, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16}
	hash, err := HashPassword("StrongPass#2026", params)
	if err != nil {
		t.Fatal(err)
	}
	ok, err := VerifyPassword("StrongPass#2026", hash)
	if err != nil || !ok {
		t.Fatalf("expected valid password match, ok=%v err=%v", ok, err)
	}
	ok, err = VerifyPassword("WrongPass#2026", hash)
	if err != nil || ok {
		t.Fatalf("expected mismatch for wrong password, ok=%v err=%v", ok, err)
	}
	if _, err := VerifyPassword("x", "$argon2id$v=19$m=0,t=1,p=1$aa$bb"); err == nil {
		t.Fatal("expected error for zero memory parameter")
	}
	DummyVerify("nobody", params)

	if HashSHA256Hex("abc") != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal("unexpected SHA-256 digest")
	}
	if !EqualConstantTime("secret", "secret") || EqualConstantTime("secret", "other") || EqualConstantTime("", "") {
		t.Fatal("EqualConstantTime failed")
	}
	hexStr, err := RandomHex(16)
	if err != nil || len(hexStr) != 32 {
		t.Fatalf("unexpected RandomHex: len=%d err=%v", len(hexStr), err)
	}
}
