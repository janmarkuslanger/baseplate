// Package password hashes passwords with argon2id. The core stores admin
// passwords with it; plugins use it for passwords of their own, such as a
// visitor login behind plugin.Registry.PublicRoute.
//
// Hash and Check each need 64 MiB of memory while they run. Bound how many
// run at once where visitors can trigger them, and limit attempts with
// package ratelimit.
package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Parameters of new hashes. A hash carries its own, so changing them keeps
// stored hashes valid.
const (
	argonTime    = 2
	argonMemory  = 64 * 1024 // KiB
	argonPar     = 2
	argonKeyLen  = 32
	argonSaltLen = 16
)

// Hash returns a salted argon2id hash of pw, encoded for storage as
// argon2id$<time>$<memory in KiB>$<parallelism>$<salt>$<key>, salt and key
// in unpadded base64. The format is stable.
func Hash(pw string) string {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonPar, argonKeyLen)
	return fmt.Sprintf("argon2id$%d$%d$%d$%s$%s", argonTime, argonMemory, argonPar,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))
}

// Check reports whether pw matches a hash made by Hash, comparing in
// constant time. It is false for a malformed hash. The cost comes from the
// hash, so only pass hashes from your own storage.
func Check(encoded, pw string) bool {
	var t, m uint32
	var p uint8
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "argon2id" {
		return false
	}
	if _, err := fmt.Sscanf(parts[1]+" "+parts[2]+" "+parts[3], "%d %d %d", &t, &m, &p); err != nil {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil {
		return false
	}
	// argon2 panics on zero parameters, and an empty key has nothing to compare.
	if t == 0 || p == 0 || len(want) == 0 {
		return false
	}
	got := argon2.IDKey([]byte(pw), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}
