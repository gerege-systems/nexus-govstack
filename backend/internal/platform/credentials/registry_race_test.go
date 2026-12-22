package credentials

import (
	"fmt"
	"sync"
	"testing"
)

// See settings: registration is init-time by convention, and the lock is what
// makes a late one safe under -race.
func TestRegisteringWhileReadingIsSafe(t *testing.T) {
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			Register(Spec{Name: fmt.Sprintf("test.race_%d", i), Env: "TEST_RACE", Description: "race test"})
		}()
		go func() {
			defer wg.Done()
			_, _ = Lookup("test.race_0")
			_ = All()
		}()
	}
	wg.Wait()
	t.Cleanup(func() {
		for i := range 8 {
			registry.Delete(fmt.Sprintf("test.race_%d", i))
		}
	})
	if _, ok := Lookup("test.race_7"); !ok {
		t.Error("a concurrent registration was lost")
	}
}
