package settings

import (
	"fmt"
	"sync"
	"testing"
)

// A module built after init — a distribution's main, a test — may register
// while a request reads. Under -race this fails if the registry is unguarded.
func TestRegisteringWhileReadingIsSafe(t *testing.T) {
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			Register(Spec{Key: fmt.Sprintf("test.race_%d", i), Kind: KindBool, Default: "false", Description: "race test"})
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
