// Package storetest holds the store's fakes for other packages' tests.
package storetest

import (
	"sync"

	"dgopher/internal/store"
)

type memorySecrets struct {
	mu     sync.Mutex
	values map[string]string
}

// MemorySecrets returns an in-process store.Secrets, so that a test never
// reaches the real keychain.
func MemorySecrets() store.Secrets {
	return &memorySecrets{values: map[string]string{}}
}

func (m *memorySecrets) Get(key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.values[key]
	if !ok {
		return "", store.ErrNotFound
	}
	return v, nil
}

func (m *memorySecrets) Set(key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.values[key] = value
	return nil
}

func (m *memorySecrets) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.values, key)
	return nil
}

func (m *memorySecrets) Available() bool { return true }
