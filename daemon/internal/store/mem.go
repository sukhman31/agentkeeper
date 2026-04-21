package store

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"time"
)

type entry struct {
	value     []byte
	expiresAt time.Time // zero means no expiry
}

func (e *entry) expired() bool {
	return !e.expiresAt.IsZero() && time.Now().After(e.expiresAt)
}

type watcher struct {
	prefix string
	ch     chan Event
}

type memStore struct {
	mu       sync.RWMutex
	data     map[string]*entry
	watchers []*watcher
}

// NewMemStore returns an in-memory Store. The sweep goroutine that expires
// TTL entries runs until ctx is cancelled, making it safe to use in tests
// without leaking goroutines.
func NewMemStore(ctx context.Context) Store {
	m := &memStore{
		data: make(map[string]*entry),
	}
	go m.sweepExpired(ctx)
	return m
}

func (m *memStore) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	e, ok := m.data[key]
	if !ok || e.expired() {
		return nil, ErrNotFound
	}
	return e.value, nil
}

func (m *memStore) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	e := &entry{value: value}
	if ttl > 0 {
		e.expiresAt = time.Now().Add(ttl)
	}
	m.data[key] = e
	m.fanOut(key, value, false)
	return nil
}

func (m *memStore) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.data, key)
	m.fanOut(key, nil, true)
	return nil
}

func (m *memStore) Watch(ctx context.Context, prefix string) (<-chan Event, error) {
	w := &watcher{
		prefix: prefix,
		ch:     make(chan Event, 64),
	}

	m.mu.Lock()
	m.watchers = append(m.watchers, w)
	m.mu.Unlock()

	go func() {
		<-ctx.Done()
		m.mu.Lock()
		for i, ww := range m.watchers {
			if ww == w {
				m.watchers = append(m.watchers[:i], m.watchers[i+1:]...)
				break
			}
		}
		m.mu.Unlock()
		close(w.ch)
	}()

	return w.ch, nil
}

func (m *memStore) CompareAndSwap(_ context.Context, key string, old, new []byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	e, exists := m.data[key]
	if old == nil {
		// Caller wants "write only if absent".
		if exists && !e.expired() {
			return false, nil
		}
	} else {
		if !exists || e.expired() || !bytes.Equal(e.value, old) {
			return false, nil
		}
	}

	m.data[key] = &entry{value: new}
	m.fanOut(key, new, false)
	return true, nil
}

// fanOut sends an event to every watcher whose prefix matches key.
// Must be called with m.mu held (read or write). Uses a non-blocking send
// so a slow consumer never stalls the caller.
func (m *memStore) fanOut(key string, value []byte, deleted bool) {
	ev := Event{Key: key, Value: value, Deleted: deleted}
	for _, w := range m.watchers {
		if strings.HasPrefix(key, w.prefix) {
			select {
			case w.ch <- ev:
			default:
			}
		}
	}
}

// sweepExpired runs every second and deletes keys whose TTL has elapsed,
// notifying watchers for each one.
func (m *memStore) sweepExpired(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.mu.Lock()
			for k, e := range m.data {
				if e.expired() {
					delete(m.data, k)
					m.fanOut(k, nil, true)
				}
			}
			m.mu.Unlock()
		}
	}
}
