package eid

import "time"

// SetClock replaces the mock ceremony's clock for a test.
func (s *EIDService) SetClock(now func() time.Time) { s.now = now }
