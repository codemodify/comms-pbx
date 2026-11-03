// Package auth is pbxd's side of signing in: its password rule, its
// session tokens (256 random bits, kept by pbxd only as their SHA-256), and
// goframework.io's auth-password hashing the passwords (Argon2id at RFC
// 9106's 64 MiB and 3 passes, NFC-normalized, rehashed when the policy
// rises).
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"unicode/utf8"

	password "goframework.io/auth-password"
)

// MinPassword and MaxPassword bound a password's length, in characters.
const (
	MinPassword = 10
	MaxPassword = 256
)

// ErrWeakPassword is a password too short or too long.
var ErrWeakPassword = fmt.Errorf("a password has %d to %d characters", MinPassword, MaxPassword)

// CheckPassword says whether a password may be set.
func CheckPassword(text string) error {
	if n := utf8.RuneCountInString(text); n < MinPassword || n > MaxPassword {
		return ErrWeakPassword
	}
	return nil
}

// hasher is the defaults' (RFC 9106's second option; four hashes at once,
// 256 MiB, the rest waiting), with room for MaxPassword's characters.
var hasher = func() *password.Hasher {
	h, err := password.New(password.Policy{MaxLength: 4 * MaxPassword})
	if err != nil {
		panic(err)
	}
	return h
}()

// Hash is a password's hash, a PHC string.
func Hash(ctx context.Context, text string) (string, error) { return hasher.Hash(ctx, text) }

// Verify says whether text is stored's password, and whether stored should
// be hashed again under today's policy. A hash it does not read (one of
// pbxd's PBKDF2 hashes from before) never matches.
func Verify(ctx context.Context, text, stored string) (ok, rehash bool) {
	ok, rehash, err := hasher.Verify(ctx, text, stored)
	return ok && err == nil, rehash
}

// Waste spends a Verify's time, for a login that has no user: an unknown
// name takes as long as a wrong password.
func Waste(ctx context.Context, text string) { hasher.VerifyMissing(ctx, text) }

// NewToken returns a session token to give out and its digest to keep.
func NewToken() (token, digest string) {
	raw := make([]byte, 32)
	rand.Read(raw)
	token = base64.RawURLEncoding.EncodeToString(raw)
	return token, Digest(token)
}

// Digest is what is kept of a token.
func Digest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
