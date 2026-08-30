package ratelimit

import (
	"sync"
	"time"
)

var (
	mu     sync.Mutex
	limits = make(map[string]time.Time)
)

func init() {
	go func() {
		for {
			time.Sleep(1 * time.Minute)
			mu.Lock()
			now := time.Now()
			for k, v := range limits {
				if now.Sub(v) > 5*time.Minute {
					delete(limits, k)
				}
			}
			mu.Unlock()
		}
	}()
}

// Check returns false if the key was checked too recently (within window).
// Otherwise it records the check and returns true.
func Check(key string, window time.Duration) bool {
	mu.Lock()
	defer mu.Unlock()

	now := time.Now()
	if last, ok := limits[key]; ok {
		if now.Sub(last) < window {
			return false
		}
	}
	limits[key] = now
	return true
}
