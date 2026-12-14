package matter

import (
	"testing"
	"time"
)

// newPhysServer builds a Server for physics tests without touching the bridge.
func newPhysServer(t *testing.T, typeKey string) *Server {
	t.Helper()
	s, err := NewServer(1, typeKey)
	if err != nil {
		t.Fatalf("NewServer(%q): %v", typeKey, err)
	}
	return s
}

func findChange(changes []AttrChange, cluster, attr string) (AttrChange, bool) {
	for _, c := range changes {
		if c.Cluster == cluster && c.Attribute == attr {
			return c, true
		}
	}
	return AttrChange{}, false
}

func TestAllDeviceTypesResolve(t *testing.T) {
	want := []string{
		"matter_tempsensor", "matter_lightsensor", "matter_smartplug", "matter_evse",
		"matter_thermostat", "matter_heatpump", "matter_dishwasher", "matter_laundrywasher",
		"matter_sitemeter", "matter_pricefeed",
	}
	for _, st := range want {
		if !IsMatterType(st) {
			t.Errorf("expected %q to be a matter type", st)
		}
		if lookupDeviceType(st) == nil {
			t.Errorf("lookupDeviceType(%q) == nil", st)
		}
	}
	if len(SimTypes()) != len(want) {
		t.Errorf("SimTypes len = %d, want %d", len(SimTypes()), len(want))
	}
}

func TestSmartPlugPhysics(t *testing.T) {
	s := newPhysServer(t, "smartplug")
	dt := s.dt
	now := time.Date(2026, 6, 25, 12, 0, 0, 0, time.UTC)

	// Off: no power.
	changes := dt.Generate(s, now)
	if c, ok := findChange(changes, "electricalPowerMeasurement", "activePower"); !ok || c.Value.(int64) != 0 {
		t.Errorf("off activePower = %v, want 0", c.Value)
	}

	// Turn on via SetValue.
	setChanges, handled := dt.SetValue(s, "on", true)
	if !handled {
		t.Fatal("SetValue on not handled")
	}
	if c, ok := findChange(setChanges, "onOff", "onOff"); !ok || c.Value != true {
		t.Errorf("onOff change = %v", c.Value)
	}

	// On: power flows and energy accumulates.
	changes = dt.Generate(s, now)
	c, ok := findChange(changes, "electricalPowerMeasurement", "activePower")
	if !ok || c.Value.(int64) <= 0 {
		t.Errorf("on activePower = %v, want > 0", c.Value)
	}
	if s.getF("energy_wh", 0) <= 0 {
		t.Error("expected energy to accumulate while on")
	}

	// External off reflects into physics.
	dt.OnExternal(s, "onOff", "onOff", false)
	if s.getBool("on", true) {
		t.Error("external off did not update physics")
	}
}

func TestThermostatStepHeats(t *testing.T) {
	s := newPhysServer(t, "thermostat")
	s.setF("local_c", 15)
	s.setF("heat_sp_c", 22)
	s.setF("system_mode", 4) // Heat

	running := 0
	thermostatStep(s, &running)
	if running&0x01 == 0 {
		t.Error("expected heat running bit set")
	}
	if s.getF("local_c", 0) <= 15 {
		t.Error("expected local temperature to rise toward setpoint")
	}

	// Setpoint change via SetValue emits a Matter attribute write.
	changes, handled := s.dt.SetValue(s, "heating_setpoint_c", 23.0)
	if !handled {
		t.Fatal("setpoint not handled")
	}
	if c, ok := findChange(changes, "thermostat", "occupiedHeatingSetpoint"); !ok || c.Value.(int) != 2300 {
		t.Errorf("occupiedHeatingSetpoint = %v, want 2300", c.Value)
	}
}

func TestEvseChargingAccumulates(t *testing.T) {
	s := newPhysServer(t, "evse")
	now := time.Now()
	if _, handled := s.dt.SetValue(s, "charging", true); !handled {
		t.Fatal("charging not handled")
	}
	changes := s.dt.Generate(s, now)
	if c, ok := findChange(changes, "energyEvse", "state"); !ok || c.Value.(int) != 3 {
		t.Errorf("evse state = %v, want 3 (charging)", c.Value)
	}
	if s.getF("session_wh", 0) <= 0 {
		t.Error("expected session energy to accumulate while charging")
	}
}

func TestApplianceCycle(t *testing.T) {
	s := newPhysServer(t, "dishwasher")
	s.setF("cycle_len", 3) // short cycle for the test
	changes, handled := s.dt.SetValue(s, "start", nil)
	if !handled {
		t.Fatal("start not handled")
	}
	if c, ok := findChange(changes, "operationalState", "operationalState"); !ok || c.Value.(int) != 1 {
		t.Errorf("start operationalState = %v, want 1 (Running)", c.Value)
	}
	// Tick down to completion; capture the last emitted change (the stop event,
	// after which Generate returns nil).
	var last []AttrChange
	for i := 0; i < 5; i++ {
		if ch := s.dt.Generate(s, time.Now()); ch != nil {
			last = ch
		}
	}
	if c, ok := findChange(last, "operationalState", "operationalState"); !ok || c.Value.(int) != 0 {
		t.Errorf("ended operationalState = %v, want 0 (Stopped)", c.Value)
	}
	if s.getBool("running", true) {
		t.Error("expected cycle to stop")
	}
}

func TestLuxToMeasured(t *testing.T) {
	if luxToMeasured(0) != 1 {
		t.Errorf("luxToMeasured(0) = %d, want 1", luxToMeasured(0))
	}
	dark := luxToMeasured(10)
	bright := luxToMeasured(50000)
	if !(bright > dark) {
		t.Errorf("expected brighter lux to encode higher: dark=%d bright=%d", dark, bright)
	}
}

func TestPasscodeAndDiscriminatorStableAndValid(t *testing.T) {
	for id := 0; id < 50; id++ {
		p := derivePasscode(id)
		if p < 1 || p > 99999998 {
			t.Errorf("passcode %d out of range for id %d", p, id)
		}
		d := deriveDiscriminator(id)
		if d < 0 || d > 0x0FFF {
			t.Errorf("discriminator %d out of range for id %d", d, id)
		}
		if derivePasscode(id) != p || deriveDiscriminator(id) != d {
			t.Errorf("derivation not stable for id %d", id)
		}
	}
}

// A Matter controller's EnableCharging/Disable reach the Go side as
// fabric-sourced attribute changes; the simulated charger must follow them.
func TestEvseFollowsMatterControllerCommands(t *testing.T) {
	s := newPhysServer(t, "evse")
	now := time.Now()
	s.dt.SetValue(s, "plugged", true)

	// Disable: a plugged car must not charge, and the UI cannot override it.
	s.dt.OnExternal(s, "energyEvse", "supplyState", float64(evseSupplyDisabled))
	s.dt.SetValue(s, "charging", true)
	if got := s.getF("session", 0); got != 2 {
		t.Fatalf("session after Disable + charging = %v, want 2 (plugged, not charging)", got)
	}
	s.dt.Generate(s, now)
	if got := s.getF("power_w", -1); got != 0 {
		t.Errorf("power while disabled = %v W, want 0", got)
	}

	// EnableCharging at 10 A (values arrive as JSON numbers, current in mA).
	s.dt.OnExternal(s, "energyEvse", "maximumChargeCurrent", float64(10_000))
	s.dt.OnExternal(s, "energyEvse", "supplyState", float64(evseSupplyChargingEnabled))
	changes := s.dt.Generate(s, now)
	if c, ok := findChange(changes, "energyEvse", "state"); !ok || c.Value.(int) != 3 {
		t.Errorf("state after EnableCharging = %v, want 3 (charging)", c.Value)
	}
	if got, want := s.getF("power_w", 0), 10*mainsVoltage; got != want {
		t.Errorf("power at 10 A = %v W, want %v", got, want)
	}

	// A limit above the charger's rating is capped at the hardware maximum.
	s.dt.OnExternal(s, "energyEvse", "maximumChargeCurrent", float64(80_000))
	if got := s.getF("max_current_a", 0); got != evseHardwareMaxA {
		t.Errorf("max_current_a = %v, want hardware cap %v", got, evseHardwareMaxA)
	}

	// Below 6 A the car pauses: charging state, but no power.
	s.dt.OnExternal(s, "energyEvse", "maximumChargeCurrent", float64(4_000))
	s.dt.Generate(s, now)
	if got := s.getF("power_w", -1); got != 0 {
		t.Errorf("power at 4 A = %v W, want 0 (below IEC 61851 minimum)", got)
	}
}

func TestEvseEnableExpiresOnWallClock(t *testing.T) {
	s := newPhysServer(t, "evse")
	real := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	wallNow = func() time.Time { return real }
	t.Cleanup(func() { wallNow = time.Now })

	s.dt.SetValue(s, "plugged", true)
	s.dt.OnExternal(s, "energyEvse", "chargingEnabledUntil", float64(real.Add(time.Hour).Unix()))
	s.dt.OnExternal(s, "energyEvse", "supplyState", float64(evseSupplyChargingEnabled))

	// Simulated time far ahead must not expire a wall-clock deadline.
	s.dt.Generate(s, real.Add(48*time.Hour))
	if got := s.getF("session", 0); got != 3 {
		t.Fatalf("session before deadline = %v, want 3", got)
	}

	real = real.Add(time.Hour)
	changes := s.dt.Generate(s, real)
	if c, ok := findChange(changes, "energyEvse", "supplyState"); !ok || c.Value.(int) != evseSupplyDisabled {
		t.Errorf("supplyState at deadline = %v, want %d (Disabled)", c.Value, evseSupplyDisabled)
	}
	if got := s.getF("session", 0); got != 2 {
		t.Errorf("session after deadline = %v, want 2 (plugged, paused)", got)
	}

	// null ChargingEnabledUntil = no deadline.
	s.dt.OnExternal(s, "energyEvse", "chargingEnabledUntil", nil)
	s.dt.OnExternal(s, "energyEvse", "supplyState", float64(evseSupplyChargingEnabled))
	real = real.Add(1000 * time.Hour)
	s.dt.Generate(s, real)
	if got := s.getF("session", 0); got != 3 {
		t.Errorf("session with no deadline = %v, want 3", got)
	}
}

func TestSiteMeterIntegratesImportAndExport(t *testing.T) {
	s := newPhysServer(t, "sitemeter")
	start := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

	s.SetSitePower(2000) // importing 2 kW
	s.dt.Generate(s, start)
	changes := s.dt.Generate(s, start.Add(30*time.Minute))
	if got := s.getF("import_wh", 0); got != 1000 {
		t.Errorf("import after 30 min at 2 kW = %v Wh, want 1000", got)
	}
	if c, ok := findChange(changes, "electricalPowerMeasurement", "activePower"); !ok || c.Value.(int64) != 2_000_000 {
		t.Errorf("activePower = %v, want 2000000 mW", c.Value)
	}

	s.SetSitePower(-3000) // exporting 3 kW
	changes = s.dt.Generate(s, start.Add(90*time.Minute))
	if got := s.getF("export_wh", 0); got != 3000 {
		t.Errorf("export after 1 h at -3 kW = %v Wh, want 3000", got)
	}
	if c, ok := findChange(changes, "electricalEnergyMeasurement", "cumulativeEnergyExported"); !ok || c.Value.(int64) != 3_000_000 {
		t.Errorf("cumulativeEnergyExported = %v, want 3000000 mWh", c.Value)
	}
	if got := s.getF("import_wh", 0); got != 1000 {
		t.Errorf("import moved while exporting: %v Wh", got)
	}

	// The meter measures the site; it must not load it.
	if got := s.PowerW(); got != 0 {
		t.Errorf("site meter PowerW = %v, want 0", got)
	}
	if !s.IsSiteMeter() {
		t.Error("sitemeter is not a site meter")
	}
	if plug := newPhysServer(t, "smartplug"); plug.IsSiteMeter() {
		t.Error("smartplug claims to be a site meter")
	}
}

func TestPriceFeedPublishesCurrentPriceAndForecast(t *testing.T) {
	s := newPhysServer(t, "pricefeed")
	now := time.Date(2026, 12, 14, 12, 34, 0, 0, time.UTC)
	wallNow = func() time.Time { return now }
	t.Cleanup(func() { wallNow = time.Now })

	changes := s.dt.Generate(s, now)
	cur, ok := findChange(changes, "commodityPrice", "currentPrice")
	if !ok {
		t.Fatal("no currentPrice published")
	}
	quarter := time.Date(2026, 12, 14, 12, 30, 0, 0, time.UTC)
	p := cur.Value.(map[string]interface{})
	if p["periodStart"] != quarter.Unix() || p["periodEnd"] != quarter.Add(15*time.Minute).Unix()-1 {
		t.Errorf("current period = %v..%v, want the quarter-hour from %v", p["periodStart"], p["periodEnd"], quarter)
	}

	fc, ok := findChange(changes, "commodityPrice", "priceForecast")
	if !ok {
		t.Fatal("no priceForecast published")
	}
	list := fc.Value.([]map[string]interface{})
	if len(list) != 56 {
		t.Fatalf("forecast has %d entries, want the spec's maximum of 56 quarter-hours", len(list))
	}
	// The spec: each entry starts after the previous one ends.
	prevEnd := p["periodEnd"].(int64)
	for i, e := range list {
		if e["periodStart"].(int64) <= prevEnd {
			t.Fatalf("forecast[%d] starts at %v, not after %v", i, e["periodStart"], prevEnd)
		}
		if e["price"].(int64) < 0 {
			t.Errorf("forecast[%d] price %v is negative", i, e["price"])
		}
		if e["periodEnd"].(int64)-e["periodStart"].(int64) != 15*60-1 {
			t.Fatalf("forecast[%d] is not a quarter-hour: %v..%v", i, e["periodStart"], e["periodEnd"])
		}
		prevEnd = e["periodEnd"].(int64)
	}

	// The same quarter-hour is published once; the next one is published anew.
	now = now.Add(5 * time.Minute) // 12:39
	if again := s.dt.Generate(s, now); again != nil {
		t.Errorf("republished within the quarter-hour: %v", again)
	}
	now = now.Add(6 * time.Minute) // 12:45
	if next := s.dt.Generate(s, now); next == nil {
		t.Error("the 12:45 quarter-hour was not published")
	}

	// A fixed price applies to every period at once, in öre.
	changes, ok = s.dt.SetValue(s, "price_sek", 1.5)
	if !ok {
		t.Fatal("price_sek rejected")
	}
	cur, _ = findChange(changes, "commodityPrice", "currentPrice")
	if got := cur.Value.(map[string]interface{})["price"]; got != int64(150) {
		t.Errorf("fixed price = %v öre, want 150", got)
	}
	fc, _ = findChange(changes, "commodityPrice", "priceForecast")
	for _, e := range fc.Value.([]map[string]interface{}) {
		if e["price"] != int64(150) {
			t.Fatalf("forecast price %v under a fixed price, want 150", e["price"])
		}
	}

	// null returns to the curve: the evening peak costs more than the night.
	s.dt.SetValue(s, "price_sek", nil)
	day := time.Date(2026, 12, 14, 0, 0, 0, 0, time.Local)
	if night, evening := pricefeedPriceSEK(s, day.Add(3*time.Hour)), pricefeedPriceSEK(s, day.Add(18*time.Hour)); evening <= night {
		t.Errorf("evening %v SEK/kWh not above night %v", evening, night)
	}
}

func TestPowerWIsWhatTheDeviceDraws(t *testing.T) {
	plug := newPhysServer(t, "smartplug")
	plug.dt.SetValue(plug, "on", true)
	plug.dt.Generate(plug, time.Now())
	if got := plug.PowerW(); got < 190 || got > 210 {
		t.Errorf("plug PowerW = %v, want ~200 W", got)
	}
	if got := newPhysServer(t, "pricefeed").PowerW(); got != 0 {
		t.Errorf("price feed PowerW = %v, want 0", got)
	}
}

// A Matter controller's Device Energy Management power adjustment caps the heat
// pump's electrical power until it ends, then the heat pump runs freely again.
func TestHeatPumpFollowsPowerAdjustment(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	wallNow = func() time.Time { return now }
	t.Cleanup(func() { wallNow = time.Now })

	s := newPhysServer(t, "heatpump")
	s.setF("local_c", 15) // cold room: the compressor runs
	s.setF("heat_sp_c", 22)
	s.dt.Generate(s, now)
	free := s.getF("power_w", 0)
	if free < 1000 {
		t.Fatalf("free-running power = %v W, want about 1143 W", free)
	}

	// What the bridge reports for PowerAdjustRequest(power 500 W, 10 min).
	s.dt.OnExternal(s, "deviceEnergyManagement", "adjustPowerMw", 500_000.0)
	s.dt.OnExternal(s, "deviceEnergyManagement", "adjustUntilUnix", float64(now.Add(10*time.Minute).Unix()))
	s.dt.Generate(s, now)
	if got := s.getF("power_w", 0); got != 500 {
		t.Errorf("power during the adjustment = %v W, want 500", got)
	}

	// The adjustment expires on the wall clock.
	now = now.Add(11 * time.Minute)
	s.dt.Generate(s, now)
	if got := s.getF("power_w", 0); got != free {
		t.Errorf("power after the adjustment = %v W, want %v", got, free)
	}

	// Thermostat changes on the composed thermostat endpoint still reach Go.
	s.dt.OnExternal(s, "thermostat", "occupiedHeatingSetpoint", 1900.0)
	if got := s.getF("heat_sp_c", 0); got != 19 {
		t.Errorf("heating setpoint = %v, want 19", got)
	}
}

// Charging targets a controller stores with SetTargets show in the EVSE's state.
func TestEvseKeepsChargingTargets(t *testing.T) {
	s := newPhysServer(t, "evse")
	targets := `[{"dayOfWeekForSequence":1,"chargingTargets":[{"targetTimeMinutesPastMidnight":420,"targetSoC":80}]}]`
	s.dt.OnExternal(s, "energyEvse", "chargingTargets", targets)
	if got := s.GetState()["charging_targets"]; got != targets {
		t.Errorf("charging_targets = %v, want %s", got, targets)
	}
}
