package main

import (
	"testing"

	"github.com/srcfl/device-simulator/internal/matter"
)

func newTestMatterSim(t *testing.T, id int, key string) *Simulator {
	t.Helper()
	ms, err := matter.NewServer(id, key)
	if err != nil {
		t.Fatal(err)
	}
	sim := &Simulator{ID: id, Protocol: "matter", Running: true, DeviceOn: true, MatterServer: ms}
	simulatorsMu.Lock()
	simulators = append(simulators, sim)
	simulatorsMu.Unlock()
	t.Cleanup(func() { removeTestSimulators(id) })
	return sim
}

// A Matter plug loads its site; the site's Matter meter reads the site's net
// power and adds nothing itself.
func TestMatterSiteMeterFollowsTheSite(t *testing.T) {
	plug := newTestMatterSim(t, 9101, "smartplug")
	meter := newTestMatterSim(t, 9102, "sitemeter")

	// The plug's physics run only with the Node bridge up; what it adds
	// once running is TestPowerWIsWhatTheDeviceDraws in internal/matter.
	if got := getPowerContribution(plug); got != 0 {
		t.Fatalf("a plug that is off contributes %v W, want 0", got)
	}
	if got := getPowerContribution(meter); got != 0 {
		t.Errorf("site meter contributes %v W, want 0", got)
	}

	feedMatterSiteMeters([]int{plug.ID, meter.ID}, 4321)
	if got := meter.MatterServer.GetState()["power_w"]; got != 4321.0 {
		t.Errorf("site meter power_w = %v, want 4321", got)
	}
}
