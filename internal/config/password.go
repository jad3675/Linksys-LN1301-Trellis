package config

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// PBKDF2-SHA256 with OWASP's 2023 iteration count. Logins are rare, and the
// ARMv8 SHA-2 instructions keep this well under a second on the MX4300.
const (
	hashPrefix     = "pbkdf2-sha256$"
	hashIterations = 600000
	minPasswordLen = 10
)

// ErrWeakPassword is returned for passwords that fail the length check.
var ErrWeakPassword = fmt.Errorf("password must be at least %d characters", minPasswordLen)

// HashPassword returns an encoded PBKDF2 hash.
func HashPassword(pw string) (string, error) {
	if len(pw) < minPasswordLen {
		return "", ErrWeakPassword
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk, err := pbkdf2.Key(sha256.New, pw, salt, hashIterations, 32)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("%s%d$%s$%s", hashPrefix, hashIterations, enc.EncodeToString(salt), enc.EncodeToString(dk)), nil
}

// CheckPassword verifies pw against an encoded hash in constant time.
func CheckPassword(encoded, pw string) bool {
	ok, _ := checkPassword(encoded, pw)
	return ok
}

func checkPassword(encoded, pw string) (bool, error) {
	if !strings.HasPrefix(encoded, hashPrefix) {
		return false, errors.New("unknown hash format")
	}
	parts := strings.Split(strings.TrimPrefix(encoded, hashPrefix), "$")
	if len(parts) != 3 {
		return false, errors.New("malformed hash")
	}
	iter, err := strconv.Atoi(parts[0])
	if err != nil || iter < 1000 || iter > 10000000 {
		return false, errors.New("bad iteration count")
	}
	enc := base64.RawStdEncoding
	salt, err := enc.DecodeString(parts[1])
	if err != nil {
		return false, err
	}
	want, err := enc.DecodeString(parts[2])
	if err != nil || len(want) == 0 {
		return false, errors.New("bad digest")
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iter, len(want))
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}
