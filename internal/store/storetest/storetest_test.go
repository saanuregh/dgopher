package storetest

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"dgopher/internal/store"
)

func TestMemorySecrets(t *testing.T) {
	sec := MemorySecrets()
	if _, err := sec.Get("k"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get absent: %v", err)
	}
	if err := sec.Set("k", "v"); err != nil {
		t.Fatal(err)
	}
	if v, err := sec.Get("k"); err != nil || v != "v" {
		t.Fatalf("get = %q, %v", v, err)
	}
	if err := sec.Delete("k"); err != nil {
		t.Fatal(err)
	}
	if _, err := sec.Get("k"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get deleted: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) { defer wg.Done(); sec.Set(fmt.Sprint(i), "x"); sec.Get(fmt.Sprint(i)) }(i)
	}
	wg.Wait()
}
