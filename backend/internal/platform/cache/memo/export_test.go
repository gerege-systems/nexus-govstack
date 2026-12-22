package memo

import "time"

// SetClock replaces the cache's clock for a test. Set it before the first Put.
func (c *Cache[V]) SetClock(now func() time.Time) { c.now = now }
