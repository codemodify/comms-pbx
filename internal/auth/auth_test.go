package auth

import (
	"context"
	"strings"
	"testing"
)

func TestHashVerify(t *testing.T) {
	ctx := context.Background()
	encoded, err := Hash(ctx, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(encoded, "$argon2id$") {
		t.Fatalf("hash %q", encoded)
	}
	if ok, rehash := Verify(ctx, "correct horse battery", encoded); !ok || rehash {
		t.Fatalf("Verify = %v, %v", ok, rehash)
	}
	if ok, _ := Verify(ctx, "wrong horse battery", encoded); ok {
		t.Fatal("a wrong password verified")
	}
	// pbxd's PBKDF2 hashes from before auth-password are not read
	if ok, _ := Verify(ctx, "correct horse battery", "pbkdf2-sha256$1000$AAAAAAAAAAAAAAAAAAAAAA$AA"); ok {
		t.Fatal("an old hash verified")
	}
	Waste(ctx, "correct horse battery")
}

func TestCheckPassword(t *testing.T) {
	if CheckPassword("short") == nil {
		t.Error("a 5-character password passed")
	}
	if CheckPassword(strings.Repeat("é", 10)) != nil {
		t.Error("10 characters (20 bytes) refused")
	}
	if CheckPassword(strings.Repeat("a", 257)) == nil {
		t.Error("257 characters passed")
	}
	if _, err := Hash(context.Background(), strings.Repeat("😀", MaxPassword)); err != nil {
		t.Errorf("the longest password, in 4-byte characters: %v", err)
	}
}

func TestToken(t *testing.T) {
	token, digest := NewToken()
	if len(token) != 43 || Digest(token) != digest || digest == token {
		t.Fatalf("token %q digest %q", token, digest)
	}
	other, _ := NewToken()
	if other == token {
		t.Fatal("two tokens alike")
	}
}
