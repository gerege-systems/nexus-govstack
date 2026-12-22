package security

import "time"

// SetClock replaces the limiter's window clock for a test.
func (l *SharedLimiter) SetClock(now func() time.Time) { l.now = now }
