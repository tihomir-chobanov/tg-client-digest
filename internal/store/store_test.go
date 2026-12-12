package store

import "testing"

// TestCloseNilStore verifies that Close is safe before pool initialization.
func TestCloseNilStore(t *testing.T) {
	store := &Store{}
	store.Close()
}
