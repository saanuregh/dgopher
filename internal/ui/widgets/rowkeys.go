package widgets

import (
	"fmt"
	"slices"
)

// RowKeys keeps keys for the rows of a list, which stay with their row
// as rows above it come and go, and so does what a row's inputs hold.
type RowKeys struct {
	keys []int
	next int
}

// NewRowKeys returns keys for n initial rows.
func NewRowKeys(n int) RowKeys {
	var k RowKeys
	for range n {
		k.Add()
	}
	return k
}

// Add appends a new key for a row added at the end.
func (k *RowKeys) Add() {
	k.next++
	k.keys = append(k.keys, k.next)
}

// Remove deletes the key at i.
func (k *RowKeys) Remove(i int) { k.keys = slices.Delete(k.keys, i, i+1) }

// ID is the numeric key for the row at i.
func (k *RowKeys) ID(i int) int { return k.keys[i] }

// Key formats a UI key for the row at i with prefix.
func (k *RowKeys) Key(prefix string, i int) string { return fmt.Sprint(prefix, k.keys[i]) }

// AppendRow adds a row at the end of a list, with a key of its own.
func AppendRow[T any](list *[]T, keys *RowKeys, row T) {
	*list = append(*list, row)
	keys.Add()
}

// DeleteRow takes the row at i out of a list, with its key.
func DeleteRow[T any](list *[]T, keys *RowKeys, i int) {
	*list = slices.Delete(*list, i, i+1)
	keys.Remove(i)
}

// DeleteRowsFunc takes out the rows del reports, from the last, with
// their keys.
func DeleteRowsFunc[T any](list *[]T, keys *RowKeys, del func(T) bool) {
	for i := len(*list) - 1; i >= 0; i-- {
		if del((*list)[i]) {
			DeleteRow(list, keys, i)
		}
	}
}
