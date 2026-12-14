package matter

import (
	"testing"
	"time"
)

// The site loop ticks every 500 ms; the physics integrate a second per step, so
// a Matter device steps once per simulated second, not on every call.
func TestPhysicsStepOncePerSimulatedSecond(t *testing.T) {
	s := newPhysServer(t, "smartplug")
	t0 := time.Unix(1_800_000_000, 0)
	steps := 0
	for i := 0; i < 10; i++ { // 5 simulated seconds at 500 ms
		if s.stepDue(t0.Add(time.Duration(i) * 500 * time.Millisecond)) {
			steps++
		}
	}
	if steps != 5 {
		t.Errorf("steps in 5 s at 500 ms ticks = %d, want 5", steps)
	}
	if !s.stepDue(t0) {
		t.Error("a clock that went backwards must step at once")
	}
}
