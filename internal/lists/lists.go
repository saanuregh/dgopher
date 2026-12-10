// Package lists holds generic helpers for slices.
package lists

import (
	"strconv"
	"strings"
)

// Map returns f of each element of s, in order. The result has len(s)
// and is never nil.
func Map[T, U any](s []T, f func(T) U) []U {
	out := make([]U, len(s))
	for i, v := range s {
		out[i] = f(v)
	}
	return out
}

// UniqueNames returns names with each repeat told apart by a number, as
// id, id_2, id_3; with foldCase, names that differ only in case repeat.
func UniqueNames(names []string, foldCase bool) []string {
	key := func(s string) string { return s }
	if foldCase {
		key = strings.ToLower
	}
	seen := make(map[string]bool, len(names))
	out := make([]string, len(names))
	for i, name := range names {
		n := name
		for k := 2; seen[key(n)]; k++ {
			n = name + "_" + strconv.Itoa(k)
		}
		seen[key(n)] = true
		out[i] = n
	}
	return out
}
