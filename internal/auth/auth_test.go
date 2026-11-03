package auth

import (
	"strings"
	"testing"
)

func TestHashVerify(t *testing.T) {
	encoded, err := Hash("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(encoded, "pbkdf2-sha256$600000$") {
		t.Fatalf("hash %q", encoded)
	}
	if ok, rehash := Verify("correct horse battery", encoded); !ok || rehash {
		t.Fatalf("Verify = %v, %v", ok, rehash)
	}
	if ok, _ := Verify("wrong horse battery", encoded); ok {
		t.Fatal("a wrong password verified")
	}
	again, _ := Hash("correct horse battery")
	if again == encoded {
		t.Fatal("two hashes of one password share a salt")
	}
}

func TestVerifyOldParametersAsksRehash(t *testing.T) {
	old, err := hash("correct horse battery", make([]byte, saltLen), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if ok, rehash := Verify("correct horse battery", old); !ok || !rehash {
		t.Fatalf("Verify = %v, %v; want true, true", ok, rehash)
	}
}

func TestVerifyMalformed(t *testing.T) {
	for _, encoded := range []string{"", "x", "pbkdf2-sha256$0$AA$AA", "bcrypt$1$AA$AA", "pbkdf2-sha256$10$!!$AA"} {
		if ok, _ := Verify("p", encoded); ok {
			t.Errorf("Verify(%q) = true", encoded)
		}
	}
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
