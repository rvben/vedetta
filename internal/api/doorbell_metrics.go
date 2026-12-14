package api

import (
	"maps"
	"sync"
)

// The press counter is monotonic for the lifetime of the server.
type doorbellMetrics struct {
	mu      sync.Mutex
	presses map[string]int64
}

func newDoorbellMetrics() *doorbellMetrics {
	return &doorbellMetrics{presses: make(map[string]int64)}
}

func (d *doorbellMetrics) recordPress(camera string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.presses[camera]++
}

func (d *doorbellMetrics) pressCounts() map[string]int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return maps.Clone(d.presses)
}
