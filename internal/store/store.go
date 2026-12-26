package store

import (
	"context"
	"errors"
	"sync"
	"time"
)

type Store interface {
	Set(key, value string, ttl time.Duration) error
	Get(key string) (value string, found bool)
	Delete(key string) (result bool)
	GetAll(includeExpired bool) map[string]string
}

type entry struct {
	value   string
	expTime time.Time
}

var (
	ErrMemoryLimit   = errors.New("store: memory limit reached")
	ErrValueTooLarge = errors.New("store: entry is larger than memory limit")
)

// entryOverhead - приблизительно накладные расходы на одну запись:
// ячейка map(заголовок ключа 16 Б + entry 40 Б) + служебные байты map.

const entryOverhead = 64

func entrySize(key, value string) int64 {
	return int64(len(key)) + int64(len(value)) + entryOverhead
}

type InMemoryStore struct {
	m        map[string]entry
	mx       sync.RWMutex
	maxBytes int64
	used     int64
}

type Option func(*InMemoryStore)

func WithMaxMemory(bytes int64) Option {
	return func(s *InMemoryStore) { s.maxBytes = bytes }
}

func NewInMemoryStore(opts ...Option) *InMemoryStore {
	s := &InMemoryStore{m: make(map[string]entry)}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func isExpired(e entry) bool { return !e.expTime.IsZero() && time.Now().After(e.expTime) }

func (s *InMemoryStore) Set(key, value string, ttl time.Duration) error {
	var expTime time.Time
	if ttl != 0 {
		expTime = time.Now().Add(ttl)
	}

	newSize := entrySize(key, value)
	if s.maxBytes > 0 && newSize > s.maxBytes {
		return ErrValueTooLarge
	}

	s.mx.Lock()
	defer s.mx.Unlock()

	delta := s.deltaLocked(key, newSize)
	if s.maxBytes > 0 && s.used+delta > s.maxBytes {
		s.deleteExpiredLocked()
		delta = s.deltaLocked(key, newSize)
		if s.used+delta > s.maxBytes {
			return ErrMemoryLimit
		}
	}
	s.m[key] = entry{value: value, expTime: expTime}
	s.used += delta
	return nil
}

func (s *InMemoryStore) Get(key string) (value string, found bool) {
	s.mx.RLock()
	defer s.mx.RUnlock()
	e, ok := s.m[key]

	if !ok {
		return "", false
	}
	if isExpired(e) {
		return "", false
	}
	return e.value, true
}

func (s *InMemoryStore) GetAll(includeExpired bool) map[string]string {
	s.mx.RLock()
	defer s.mx.RUnlock()

	result := make(map[string]string, len(s.m))
	for k, e := range s.m {
		if !includeExpired && isExpired(e) {
			continue
		}
		result[k] = e.value
	}
	return result
}

func (s *InMemoryStore) Delete(key string) (result bool) {
	s.mx.Lock()
	defer s.mx.Unlock()
	e, ok := s.m[key]

	if !ok {
		return false
	}
	if isExpired(e) {
		return false
	}
	s.removeLocked(key, e)
	return true
}

func (s *InMemoryStore) RunJanitor(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.deleteExpired()
		}
	}
}

func (s *InMemoryStore) deleteExpired() {
	s.mx.Lock()
	defer s.mx.Unlock()
	s.deleteExpiredLocked()
}

func (s *InMemoryStore) deleteExpiredLocked() {
	for k, e := range s.m {
		if isExpired(e) {
			s.removeLocked(k, e)
		}
	}
}

func (s *InMemoryStore) removeLocked(key string, e entry) {
	delete(s.m, key)
	s.used -= entrySize(key, e.value)
}

func (s *InMemoryStore) deltaLocked(key string, newSize int64) int64 {
	if old, ok := s.m[key]; ok {
		return newSize - entrySize(key, old.value)
	}
	return newSize
}
