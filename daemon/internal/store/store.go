package store

import (
	"context"
	"errors"
	"time"
)

// ErrNotFound is returned by Get when the key does not exist or has expired.
var ErrNotFound = errors.New("key not found")

// Event is delivered to Watch subscribers when a key under their prefix changes.
type Event struct {
	Key     string
	Value   []byte // nil when Deleted is true
	Deleted bool
}

// Store is the five-method abstraction every subsystem writes against.
// Swapping the backend (MemStore → RaftStore → RedisStore) is a one-line
// change in main.go — nothing above this interface changes.
type Store interface {
	// Get returns the value for key. Returns ErrNotFound if the key does not
	// exist or its TTL has expired.
	Get(ctx context.Context, key string) ([]byte, error)

	// Set writes value under key. ttl=0 means no expiry.
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error

	// Delete removes key. A no-op if the key does not exist.
	Delete(ctx context.Context, key string) error

	// Watch returns a channel that receives an Event each time a key whose
	// name starts with prefix is created, updated, or deleted. The channel
	// is closed when ctx is cancelled. Slow consumers cause events to be
	// dropped, not blocked.
	Watch(ctx context.Context, prefix string) (<-chan Event, error)

	// CompareAndSwap atomically writes new only if the current stored value
	// equals old. Pass old=nil to express "only write if the key is absent".
	// Returns true if the swap succeeded.
	CompareAndSwap(ctx context.Context, key string, old, new []byte) (bool, error)
}
