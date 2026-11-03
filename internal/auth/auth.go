// Package auth hashes passwords and makes session tokens, until
// goframework.io has authentication building blocks (goframework-gaps.md
// #9). Passwords are PBKDF2-HMAC-SHA256 from the standard library, at
// OWASP's 600 000 iterations, the parameters kept in the hash so that they
// can rise later; tokens are 256 random bits, kept by pbxd only as their
// SHA-256.
package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Iterations is PBKDF2's count for new hashes.
const Iterations = 600_000

const (
	scheme  = "pbkdf2-sha256"
	saltLen = 16
	keyLen  = 32
)

// MinPassword and MaxPassword bound a password's length, in characters.
const (
	MinPassword = 10
	MaxPassword = 256
)

// ErrWeakPassword is a password too short or too long.
var ErrWeakPassword = fmt.Errorf("a password has %d to %d characters", MinPassword, MaxPassword)

var b64 = base64.RawStdEncoding

// CheckPassword says whether password may be set.
func CheckPassword(password string) error {
	if n := utf8.RuneCountInString(password); n < MinPassword || n > MaxPassword {
		return ErrWeakPassword
	}
	return nil
}

// Hash returns password's hash: "pbkdf2-sha256$<iterations>$<salt>$<key>".
func Hash(password string) (string, error) {
	salt := make([]byte, saltLen)
	rand.Read(salt)
	return hash(password, salt, Iterations)
}

func hash(password string, salt []byte, iterations int) (string, error) {
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, keyLen)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s$%d$%s$%s", scheme, iterations, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// Verify says whether password matches encoded, and whether encoded should
// be hashed again because its parameters are older than today's.
func Verify(password, encoded string) (ok, rehash bool) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != scheme {
		return false, false
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations < 1 {
		return false, false
	}
	salt, err1 := b64.DecodeString(parts[2])
	want, err2 := b64.DecodeString(parts[3])
	if err1 != nil || err2 != nil {
		return false, false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iterations, len(want))
	if err != nil || subtle.ConstantTimeCompare(got, want) != 1 {
		return false, false
	}
	return true, iterations < Iterations
}

// dummy is a hash Verify runs against when there is no user, so that an
// unknown login takes as long as a wrong password.
var dummy, _ = hash("not a password", make([]byte, saltLen), Iterations)

// Waste spends a Verify's time.
func Waste(password string) { Verify(password, dummy) }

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
