package password

import (
	"strings"
	"testing"
)

// storedHash was made by the hash function in internal/auth before this
// package existed; databases of existing sites hold such hashes.
const storedHash = "argon2id$2$65536$2$hc2XQ0uYO6yJ5rM3Z7t56Q$GmA1Rs/gQdTVOG2ZLmbkJKNsrlzjp77gpn/GsARb34k"

func TestHashAndCheck(t *testing.T) {
	h := Hash("geheim")
	if !Check(h, "geheim") {
		t.Fatal("correct password rejected")
	}
	if Check(h, "falsch") || Check(h, "") {
		t.Fatal("wrong password accepted")
	}
	if Hash("geheim") == h {
		t.Fatal("hash must be salted")
	}
}

func TestStoredHashStillVerifies(t *testing.T) {
	if !Check(storedHash, "sehr-geheim-123") {
		t.Fatal("hash from an existing database rejected")
	}
	if Check(storedHash, "sehr-geheim-124") {
		t.Fatal("wrong password accepted")
	}
}

// New hashes keep the format, parameters and lengths of stored ones, so an
// older binary can still read them.
func TestHashFormat(t *testing.T) {
	want, got := strings.Split(storedHash, "$"), strings.Split(Hash("x"), "$")
	if len(got) != len(want) {
		t.Fatalf("%d parts, want %d", len(got), len(want))
	}
	for i := range 4 {
		if got[i] != want[i] {
			t.Errorf("part %d = %q, want %q", i, got[i], want[i])
		}
	}
	for i := 4; i < 6; i++ {
		if len(got[i]) != len(want[i]) {
			t.Errorf("part %d has length %d, want %d", i, len(got[i]), len(want[i]))
		}
	}
}

func TestCheckRejectsMalformedHashes(t *testing.T) {
	for name, h := range map[string]string{
		"empty":            "",
		"garbage":          "garbage",
		"other algorithm":  "argon2i$2$65536$2$c2FsdHNhbHQ$a2V5a2V5",
		"missing key":      "argon2id$2$65536$2$c2FsdHNhbHQ",
		"empty key":        "argon2id$2$65536$2$c2FsdHNhbHQ$",
		"not a number":     "argon2id$x$65536$2$c2FsdHNhbHQ$a2V5a2V5",
		"zero time":        "argon2id$0$65536$2$c2FsdHNhbHQ$a2V5a2V5",
		"zero parallelism": "argon2id$2$65536$0$c2FsdHNhbHQ$a2V5a2V5",
		"parallelism 256":  "argon2id$2$65536$256$c2FsdHNhbHQ$a2V5a2V5",
		"bad salt":         "argon2id$2$65536$2$!$a2V5a2V5",
		"bad key":          "argon2id$2$65536$2$c2FsdHNhbHQ$!",
	} {
		if Check(h, "") {
			t.Errorf("%s: accepted", name)
		}
	}
}
