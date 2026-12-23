package identity

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

// Hasher hashes and verifies passwords. Verify reports needsRehash when the
// hash is valid but uses another algorithm or weaker parameters; the login
// flow then stores a fresh hash.
type Hasher interface {
	Hash(password string) (string, error)
	Verify(password, encoded string) (ok, needsRehash bool, err error)
}

// Argon2id hashes with argon2id in the PHC string format
// ($argon2id$v=19$m=…,t=…,p=…$salt$hash) and verifies legacy bcrypt hashes
// ($2a$, $2b$, $2y$), which always need a rehash.
type Argon2id struct {
	Memory  uint32 // KiB
	Time    uint32
	Threads uint8
	SaltLen uint32
	KeyLen  uint32
	// Concurrency caps the hashes computed at once (each holds Memory KiB):
	// a login burst queues instead of exhausting memory. Hashing is CPU
	// bound, so more than the CPUs adds no throughput. Default GOMAXPROCS.
	Concurrency int

	once sync.Once
	sem  chan struct{}
}

// key runs argon2id under the concurrency cap.
func (h *Argon2id) key(password, salt []byte, t, m uint32, p uint8, n uint32) []byte {
	h.once.Do(func() {
		c := h.Concurrency
		if c <= 0 {
			c = runtime.GOMAXPROCS(0)
		}
		h.sem = make(chan struct{}, c)
	})
	h.sem <- struct{}{}
	defer func() { <-h.sem }()
	return argon2.IDKey(password, salt, t, m, p, n)
}

// DefaultArgon2id uses the OWASP baseline: 19 MiB, 2 iterations, 1 lane.
func DefaultArgon2id() *Argon2id {
	return &Argon2id{Memory: 19 * 1024, Time: 2, Threads: 1, SaltLen: 16, KeyLen: 32}
}

var errMalformedHash = errors.New("identity: malformed password hash")

// Hash returns the PHC string of password.
func (h *Argon2id) Hash(password string) (string, error) {
	salt := make([]byte, h.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := h.key([]byte(password), salt, h.Time, h.Memory, h.Threads, h.KeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, h.Memory, h.Time, h.Threads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// Verify checks password against an argon2id or bcrypt hash in constant time.
func (h *Argon2id) Verify(password, encoded string) (bool, bool, error) {
	switch {
	case strings.HasPrefix(encoded, "$argon2id$"):
		return h.verifyArgon(password, encoded)
	case strings.HasPrefix(encoded, "$2a$"), strings.HasPrefix(encoded, "$2b$"), strings.HasPrefix(encoded, "$2y$"):
		err := bcrypt.CompareHashAndPassword([]byte(encoded), []byte(password))
		if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
			return false, false, nil
		}
		if err != nil {
			return false, false, err
		}
		return true, true, nil
	default:
		return false, false, errMalformedHash
	}
}

func (h *Argon2id) verifyArgon(password, encoded string) (bool, bool, error) {
	parts := strings.Split(encoded, "$")
	// "", "argon2id", "v=19", "m=…,t=…,p=…", salt, hash
	if len(parts) != 6 {
		return false, false, errMalformedHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, false, errMalformedHash
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || m == 0 || t == 0 || p == 0 {
		return false, false, errMalformedHash
	}
	// Refuse absurd parameters from a tampered row (memory exhaustion).
	if m > 1<<22 || t > 64 {
		return false, false, errMalformedHash
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return false, false, errMalformedHash
	}
	want, err := b64.DecodeString(parts[5])
	if err != nil || len(want) == 0 || len(want) > 1024 {
		return false, false, errMalformedHash
	}
	got := h.key([]byte(password), salt, t, m, p, uint32(len(want))) // #nosec G115 -- len(want) ≤ 1024, checked above
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return false, false, nil
	}
	rehash := m < h.Memory || t < h.Time || p < h.Threads || uint32(len(salt)) < h.SaltLen || uint32(len(want)) < h.KeyLen // #nosec G115 -- salt and key lengths come from a parsed hash, ≤ 1024
	return true, rehash, nil
}
