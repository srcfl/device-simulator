package matter

import (
	"math"
	"strings"
	"time"
)

// deviceType describes one Matter device type the simulator supports: its
// bridge key, UI metadata, the Matter attribute defaults sent at creation, the
// initial physics state, and the functions that drive/control it. Device
// physics live here in Go; the bridge only mirrors the resulting attributes.
type deviceType struct {
	Key            string // bridge key, e.g. "thermostat"
	SimType        string // createSimulator type, e.g. "matter_thermostat"
	Label          string // UI label
	Icon           string // UI icon
	SerialTag      string // short serial infix
	MatterDefaults map[string]float64
	InitPhys       map[string]float64
	Generate       func(s *Server, t time.Time) []AttrChange
	SetValue       func(s *Server, key string, value interface{}) ([]AttrChange, bool)
	OnExternal     func(s *Server, cluster, attribute string, value interface{})
	// SiteMeter marks a meter that measures its site's grid connection. The
	// site feeds it the net power (SetSitePower) and it adds no load itself.
	SiteMeter bool
}

// energyChange wraps a cumulative imported energy value (mWh) for the bridge.
func energyChange(wh float64) AttrChange {
	return AttrChange{Cluster: "electricalEnergyMeasurement", Attribute: "cumulativeEnergyImported", Value: int64(wh * 1000)}
}

func powerChanges(watts, voltage float64) []AttrChange {
	current := 0.0
	if voltage > 0 {
		current = watts / voltage
	}
	return []AttrChange{
		{Cluster: "electricalPowerMeasurement", Attribute: "activePower", Value: int64(watts * 1000)},
		{Cluster: "electricalPowerMeasurement", Attribute: "rmsVoltage", Value: int64(voltage * 1000)},
		{Cluster: "electricalPowerMeasurement", Attribute: "rmsCurrent", Value: int64(current * 1000)},
		// Voltage and ActiveCurrent are what the Heat Pump device type requires
		// of its Electrical Sensor (Device Library 14.5); every metered device
		// reports them.
		{Cluster: "electricalPowerMeasurement", Attribute: "voltage", Value: int64(voltage * 1000)},
		{Cluster: "electricalPowerMeasurement", Attribute: "activeCurrent", Value: int64(current * 1000)},
	}
}

const mainsVoltage = 230.0

// EVSE limits. A charger cannot go above its hardware rating, and IEC 61851
// gives 6 A as the lowest current an EV accepts: below it the car pauses.
const (
	evseHardwareMaxA = 32.0
	evseMinChargeA   = 6.0
)

// Matter EnergyEvse SupplyState values (Matter 1.6 § 9.3.7.6).
const (
	evseSupplyDisabled        = 0
	evseSupplyChargingEnabled = 1
	evseSupplyEnabled         = 5
)

// wallNow is the real clock. A controller's ChargingEnabledUntil is a wall-clock
// deadline, so it expires on real time even when the site runs simulated time.
var wallNow = time.Now

var deviceTypes = map[string]*deviceType{
	"tempsensor": {
		Key: "tempsensor", SimType: "matter_tempsensor", Label: "Temperature Sensor", Icon: "🌡️", SerialTag: "TS",
		MatterDefaults: map[string]float64{"measuredValue": 2000},
		InitPhys:       map[string]float64{"base_temp": 20, "amplitude": 6},
		Generate: func(s *Server, t time.Time) []AttrChange {
			var tempC float64
			if s.getF("override", 0) != 0 {
				tempC = s.getF("override_c", 20)
			} else {
				hour := float64(t.Hour()) + float64(t.Minute())/60
				tempC = s.getF("base_temp", 20) + s.getF("amplitude", 6)*math.Sin((hour-9)/24*2*math.Pi)
			}
			s.setF("temperature_c", round1(tempC))
			return []AttrChange{{Cluster: "temperatureMeasurement", Attribute: "measuredValue", Value: int(math.Round(tempC * 100))}}
		},
		SetValue: func(s *Server, key string, value interface{}) ([]AttrChange, bool) {
			switch key {
			case "temperature_c", "value":
				if f, ok := toFloat(value); ok {
					s.setF("override", 1)
					s.setF("override_c", f)
					s.setF("temperature_c", round1(f))
					return []AttrChange{{Cluster: "temperatureMeasurement", Attribute: "measuredValue", Value: int(math.Round(f * 100))}}, true
				}
			case "auto":
				s.setF("override", 0)
				return nil, true
			}
			return nil, false
		},
	},

	"lightsensor": {
		Key: "lightsensor", SimType: "matter_lightsensor", Label: "Light Sensor", Icon: "💡", SerialTag: "LS",
		MatterDefaults: map[string]float64{"measuredValue": 1},
		InitPhys:       map[string]float64{"max_lux": 50000, "sunrise": 6, "sunset": 20},
		Generate: func(s *Server, t time.Time) []AttrChange {
			var lux float64
			if s.getF("override", 0) != 0 {
				lux = s.getF("override_lux", 0)
			} else {
				hour := float64(t.Hour()) + float64(t.Minute())/60
				sunrise, sunset := s.getF("sunrise", 6), s.getF("sunset", 20)
				if hour > sunrise && hour < sunset {
					lux = s.getF("max_lux", 50000) * math.Sin((hour-sunrise)/(sunset-sunrise)*math.Pi)
				}
			}
			s.setF("lux", math.Round(lux))
			return []AttrChange{{Cluster: "illuminanceMeasurement", Attribute: "measuredValue", Value: luxToMeasured(lux)}}
		},
		SetValue: func(s *Server, key string, value interface{}) ([]AttrChange, bool) {
			switch key {
			case "lux", "value":
				if f, ok := toFloat(value); ok {
					s.setF("override", 1)
					s.setF("override_lux", f)
					s.setF("lux", math.Round(f))
					return []AttrChange{{Cluster: "illuminanceMeasurement", Attribute: "measuredValue", Value: luxToMeasured(f)}}, true
				}
			case "auto":
				s.setF("override", 0)
				return nil, true
			}
			return nil, false
		},
	},

	"smartplug": {
		Key: "smartplug", SimType: "matter_smartplug", Label: "Smart Plug", Icon: "🔌", SerialTag: "SP",
		MatterDefaults: map[string]float64{"onOff": 0},
		InitPhys:       map[string]float64{"on": 0, "load_w": 200, "energy_wh": 0},
		Generate: func(s *Server, t time.Time) []AttrChange {
			on := s.getBool("on", false)
			var watts float64
			if on {
				load := s.getF("load_w", 200)
				watts = load * (1 + 0.02*math.Sin(float64(t.Unix())))
				s.addF("energy_wh", watts/3600.0)
			}
			s.setF("power_w", round1(watts))
			changes := powerChanges(watts, mainsVoltage)
			changes = append(changes, energyChange(s.getF("energy_wh", 0)))
			return changes
		},
		SetValue: func(s *Server, key string, value interface{}) ([]AttrChange, bool) {
			switch key {
			case "on":
				on := toBool(value)
				s.setBool("on", on)
				return []AttrChange{{Cluster: "onOff", Attribute: "onOff", Value: on}}, true
			case "load_w":
				if f, ok := toFloat(value); ok {
					s.setF("load_w", f)
					return nil, true
				}
			}
			return nil, false
		},
		OnExternal: func(s *Server, cluster, attribute string, value interface{}) {
			if cluster == "onOff" && attribute == "onOff" {
				s.setBool("on", toBool(value))
			}
		},
	},

	"evse": {
		Key: "evse", SimType: "matter_evse", Label: "EVSE Charger", Icon: "🚗", SerialTag: "EV",
		MatterDefaults: map[string]float64{"minimumChargeCurrent": 6000, "maximumChargeCurrent": 32000},
		// supply_enabled mirrors SupplyState; enabled_until is the controller's
		// ChargingEnabledUntil in Unix seconds (0 = no deadline).
		InitPhys: map[string]float64{"session": 0, "max_current_a": 32, "energy_wh": 0, "session_wh": 0,
			"supply_enabled": 1, "enabled_until": 0},
		Generate: func(s *Server, t time.Time) []AttrChange {
			var changes []AttrChange
			if until := s.getF("enabled_until", 0); until > 0 && s.getBool("supply_enabled", true) &&
				float64(wallNow().Unix()) >= until {
				// The controller's enable expired: stop like a real EVSE would.
				evseSetSupply(s, false)
				changes = append(changes, AttrChange{Cluster: "energyEvse", Attribute: "supplyState", Value: evseSupplyDisabled})
			}
			session := int(s.getF("session", 0)) // 0 unplugged, 2 plugged, 3 charging
			var watts float64
			if session == 3 && s.getF("max_current_a", 32) >= evseMinChargeA {
				watts = s.getF("max_current_a", 32) * mainsVoltage
				s.addF("energy_wh", watts/3600.0)
				s.addF("session_wh", watts/3600.0)
			}
			s.setF("power_w", round1(watts))
			changes = append(changes,
				AttrChange{Cluster: "energyEvse", Attribute: "state", Value: session},
				AttrChange{Cluster: "energyEvse", Attribute: "sessionEnergyCharged", Value: int64(s.getF("session_wh", 0) * 1000)},
			)
			changes = append(changes, powerChanges(watts, mainsVoltage)...)
			changes = append(changes, energyChange(s.getF("energy_wh", 0)))
			return changes
		},
		SetValue: func(s *Server, key string, value interface{}) ([]AttrChange, bool) {
			switch key {
			case "plugged":
				if toBool(value) {
					s.setF("session", 2)
				} else {
					s.setF("session", 0)
					s.setF("session_wh", 0)
				}
				return []AttrChange{{Cluster: "energyEvse", Attribute: "state", Value: int(s.getF("session", 0))}}, true
			case "charging":
				if toBool(value) {
					if !s.getBool("supply_enabled", true) {
						// A Matter controller disabled the supply: the charger refuses.
						return nil, true
					}
					s.setF("session", 3)
				} else if s.getF("session", 0) == 3 {
					s.setF("session", 2)
				}
				return []AttrChange{{Cluster: "energyEvse", Attribute: "state", Value: int(s.getF("session", 0))}}, true
			case "max_current_a":
				if f, ok := toFloat(value); ok {
					s.setF("max_current_a", math.Max(0, math.Min(f, evseHardwareMaxA)))
					return nil, true
				}
			}
			return nil, false
		},
		// A Matter controller (an EMS, Home Assistant, Apple Home) drives the
		// charger through EnableCharging and Disable. The bridge records each
		// command in the cluster state; the charger follows it here.
		OnExternal: func(s *Server, cluster, attribute string, value interface{}) {
			if cluster != "energyEvse" {
				return
			}
			switch attribute {
			case "supplyState":
				if f, ok := toFloat(value); ok {
					evseSetSupply(s, f == evseSupplyChargingEnabled || f == evseSupplyEnabled)
				}
			case "maximumChargeCurrent":
				if mA, ok := toFloat(value); ok {
					s.setF("max_current_a", math.Max(0, math.Min(mA/1000, evseHardwareMaxA)))
				}
			case "chargingEnabledUntil":
				until, ok := toFloat(value) // null = no deadline
				if !ok {
					until = 0
				}
				s.setF("enabled_until", until)
			case "chargingTargets":
				// The weekday schedules a controller stored with SetTargets, as JSON.
				if text, ok := value.(string); ok {
					s.setExtra("charging_targets", text)
				}
			}
		},
	},

	"sitemeter": {
		Key: "sitemeter", SimType: "matter_sitemeter", Label: "Electricity Meter (site)", Icon: "📟", SerialTag: "EM",
		SiteMeter: true,
		// power_w is the site's net power at the grid connection: positive
		// import, negative export. Off a site it holds what SetValue gave it.
		InitPhys: map[string]float64{"power_w": 0, "import_wh": 0, "export_wh": 0, "last_tick_unix_ms": 0},
		Generate: func(s *Server, t time.Time) []AttrChange {
			watts := s.getF("power_w", 0)
			// Integrate over the site's own clock, so the energy agrees with
			// the site's Modbus meter when the simulation runs faster.
			nowMs := float64(t.UnixMilli())
			if last := s.getF("last_tick_unix_ms", 0); last > 0 && nowMs > last {
				hours := (nowMs - last) / 3_600_000
				if watts > 0 {
					s.addF("import_wh", watts*hours)
				} else {
					s.addF("export_wh", -watts*hours)
				}
			}
			s.setF("last_tick_unix_ms", nowMs)
			return []AttrChange{
				{Cluster: "electricalPowerMeasurement", Attribute: "activePower", Value: int64(watts * 1000)},
				{Cluster: "electricalPowerMeasurement", Attribute: "rmsVoltage", Value: int64(mainsVoltage * 1000)},
				{Cluster: "electricalPowerMeasurement", Attribute: "rmsCurrent", Value: int64(math.Abs(watts) / mainsVoltage * 1000)},
				{Cluster: "electricalEnergyMeasurement", Attribute: "cumulativeEnergyImported", Value: int64(s.getF("import_wh", 0) * 1000)},
				{Cluster: "electricalEnergyMeasurement", Attribute: "cumulativeEnergyExported", Value: int64(s.getF("export_wh", 0) * 1000)},
			}
		},
		SetValue: func(s *Server, key string, value interface{}) ([]AttrChange, bool) {
			if key == "power_w" {
				if f, ok := toFloat(value); ok {
					s.setF("power_w", f)
					return nil, true
				}
			}
			return nil, false
		},
	},

	"pricefeed": {
		Key: "pricefeed", SimType: "matter_pricefeed", Label: "Electricity Price Feed", Icon: "💱", SerialTag: "PF",
		// base_sek and spread_sek shape the day's spot curve in SEK/kWh;
		// fixed_sek >= 0 replaces the curve with one price for every period.
		InitPhys: map[string]float64{"base_sek": 1.0, "spread_sek": 0.8, "fixed_sek": -1, "published_period_unix": 0},
		Generate: func(s *Server, t time.Time) []AttrChange {
			// Wall clock, not site time: the devices that read the price
			// compare its periods with their own clocks.
			start := wallNow().Truncate(pricefeedPeriodLen)
			if float64(start.Unix()) == s.getF("published_period_unix", 0) {
				return nil // this quarter-hour is already published
			}
			return pricefeedChanges(s, start)
		},
		SetValue: func(s *Server, key string, value interface{}) ([]AttrChange, bool) {
			switch key {
			case "price_sek":
				// A number fixes the price; null or a negative number returns to the curve.
				f, ok := toFloat(value)
				if !ok || f < 0 {
					f = -1
				}
				s.setF("fixed_sek", f)
			case "base_sek", "spread_sek":
				f, ok := toFloat(value)
				if !ok {
					return nil, false
				}
				s.setF(key, f)
			default:
				return nil, false
			}
			return pricefeedChanges(s, wallNow().Truncate(pricefeedPeriodLen)), true
		},
	},

	"thermostat": {
		Key: "thermostat", SimType: "matter_thermostat", Label: "Thermostat", Icon: "🎛️", SerialTag: "TH",
		MatterDefaults: map[string]float64{
			"localTemperature": 2100, "occupiedHeatingSetpoint": 2100,
			"occupiedCoolingSetpoint": 2600, "systemMode": 4,
		},
		InitPhys: map[string]float64{"local_c": 21, "ambient_c": 18, "heat_sp_c": 21, "cool_sp_c": 26, "system_mode": 4},
		Generate: func(s *Server, t time.Time) []AttrChange {
			return thermostatStep(s, nil)
		},
		SetValue:   thermostatSetValue,
		OnExternal: thermostatOnExternal,
	},

	"heatpump": {
		Key: "heatpump", SimType: "matter_heatpump", Label: "Heat Pump", Icon: "♨️", SerialTag: "HP",
		MatterDefaults: map[string]float64{
			"localTemperature": 2100, "occupiedHeatingSetpoint": 2100,
			"occupiedCoolingSetpoint": 2600, "systemMode": 4,
		},
		InitPhys: map[string]float64{
			"local_c": 21, "ambient_c": 5, "heat_sp_c": 21, "cool_sp_c": 26,
			"system_mode": 4, "cop": 3.5, "thermal_w": 4000, "energy_wh": 0,
		},
		Generate: func(s *Server, t time.Time) []AttrChange {
			running := 0
			changes := thermostatStep(s, &running)
			var watts float64
			if running != 0 {
				watts = s.getF("thermal_w", 4000) / s.getF("cop", 3.5)
				// A Device Energy Management power adjustment from a controller
				// caps the compressor's electrical power until it ends. The
				// deadline is on the wall clock, like the controller's.
				if heatpumpAdjustActive(s) {
					watts = math.Min(watts, s.getF("adjust_w", watts))
				}
				s.addF("energy_wh", watts/3600.0)
			}
			s.setF("power_w", round1(watts))
			changes = append(changes, powerChanges(watts, mainsVoltage)...)
			changes = append(changes, energyChange(s.getF("energy_wh", 0)))
			return changes
		},
		SetValue:   thermostatSetValue,
		OnExternal: heatpumpOnExternal,
	},

	"dishwasher": {
		Key: "dishwasher", SimType: "matter_dishwasher", Label: "Dishwasher", Icon: "🍽️", SerialTag: "DW",
		InitPhys: map[string]float64{"running": 0, "countdown": 0, "cycle_len": 5400},
		Generate: applianceGenerate,
		SetValue: applianceSetValue,
	},

	"laundrywasher": {
		Key: "laundrywasher", SimType: "matter_laundrywasher", Label: "Washing Machine", Icon: "🧺", SerialTag: "WM",
		InitPhys: map[string]float64{"running": 0, "countdown": 0, "cycle_len": 7200},
		Generate: applianceGenerate,
		SetValue: applianceSetValue,
	},
}

// thermostatStep advances a first-order thermal plant toward the active
// setpoint. When runningOut is non-nil it receives the running-state bitmap.
func thermostatStep(s *Server, runningOut *int) []AttrChange {
	local := s.getF("local_c", 21)
	ambient := s.getF("ambient_c", 18)
	mode := int(s.getF("system_mode", 4))
	heatSp := s.getF("heat_sp_c", 21)
	coolSp := s.getF("cool_sp_c", 26)

	local += (ambient - local) * 0.01 // passive drift toward ambient
	running := 0
	if (mode == 4 || mode == 1) && local < heatSp { // Heat or Auto
		local += math.Min(0.2, (heatSp-local)*0.2)
		running |= 0x01 // heat
	}
	if (mode == 3 || mode == 1) && local > coolSp { // Cool or Auto
		local -= math.Min(0.2, (local-coolSp)*0.2)
		running |= 0x02 // cool
	}
	s.setF("local_c", round1(local))
	if runningOut != nil {
		*runningOut = running
	}
	return []AttrChange{
		{Cluster: "thermostat", Attribute: "localTemperature", Value: int(math.Round(local * 100))},
		{Cluster: "thermostat", Attribute: "thermostatRunningState", Value: running},
	}
}

func thermostatSetValue(s *Server, key string, value interface{}) ([]AttrChange, bool) {
	f, ok := toFloat(value)
	switch key {
	case "heating_setpoint_c":
		if ok {
			s.setF("heat_sp_c", f)
			return []AttrChange{{Cluster: "thermostat", Attribute: "occupiedHeatingSetpoint", Value: int(math.Round(f * 100))}}, true
		}
	case "cooling_setpoint_c":
		if ok {
			s.setF("cool_sp_c", f)
			return []AttrChange{{Cluster: "thermostat", Attribute: "occupiedCoolingSetpoint", Value: int(math.Round(f * 100))}}, true
		}
	case "system_mode":
		if ok {
			s.setF("system_mode", f)
			return []AttrChange{{Cluster: "thermostat", Attribute: "systemMode", Value: int(f)}}, true
		}
	}
	return nil, false
}

func thermostatOnExternal(s *Server, cluster, attribute string, value interface{}) {
	if cluster != "thermostat" {
		return
	}
	f, ok := toFloat(value)
	if !ok {
		return
	}
	switch attribute {
	case "occupiedHeatingSetpoint":
		s.setF("heat_sp_c", f/100)
	case "occupiedCoolingSetpoint":
		s.setF("cool_sp_c", f/100)
	case "systemMode":
		s.setF("system_mode", f)
	}
}

// heatpumpAdjustActive reports whether a controller's Device Energy Management
// power adjustment is in force: the bridge sends its end time, and 0 when it
// ends early.
func heatpumpAdjustActive(s *Server) bool {
	until := s.getF("adjust_until_unix", 0)
	return until > 0 && float64(wallNow().Unix()) < until
}

// heatpumpOnExternal follows a controller's power adjustment and, through the
// thermostat endpoint, its setpoint and mode changes.
func heatpumpOnExternal(s *Server, cluster, attribute string, value interface{}) {
	if cluster != "deviceEnergyManagement" {
		thermostatOnExternal(s, cluster, attribute, value)
		return
	}
	f, ok := toFloat(value)
	if !ok {
		return
	}
	switch attribute {
	case "adjustPowerMw":
		s.setF("adjust_w", f/1000)
	case "adjustUntilUnix":
		s.setF("adjust_until_unix", f)
	}
}

// applianceGenerate drives the dishwasher / washing-machine timed cycle.
func applianceGenerate(s *Server, t time.Time) []AttrChange {
	if !s.getBool("running", false) {
		return nil
	}
	countdown := s.addF("countdown", -1)
	if countdown <= 0 {
		s.setBool("running", false)
		s.setF("countdown", 0)
		return []AttrChange{
			{Cluster: "operationalState", Attribute: "operationalState", Value: 0}, // Stopped
			{Cluster: "operationalState", Attribute: "countdownTime", Value: 0},
		}
	}
	return []AttrChange{
		{Cluster: "operationalState", Attribute: "operationalState", Value: 1}, // Running
		{Cluster: "operationalState", Attribute: "countdownTime", Value: int(countdown)},
	}
}

func applianceSetValue(s *Server, key string, value interface{}) ([]AttrChange, bool) {
	switch key {
	case "start":
		s.setBool("running", true)
		s.setF("countdown", s.getF("cycle_len", 5400))
		return []AttrChange{
			{Cluster: "operationalState", Attribute: "operationalState", Value: 1},
			{Cluster: "operationalState", Attribute: "countdownTime", Value: int(s.getF("cycle_len", 5400))},
		}, true
	case "stop":
		s.setBool("running", false)
		s.setF("countdown", 0)
		return []AttrChange{
			{Cluster: "operationalState", Attribute: "operationalState", Value: 0},
			{Cluster: "operationalState", Attribute: "countdownTime", Value: 0},
		}, true
	}
	return nil, false
}

// lookupDeviceType accepts both the short key ("thermostat") and the full
// createSimulator type ("matter_thermostat").
func lookupDeviceType(key string) *deviceType {
	key = strings.TrimPrefix(key, "matter_")
	return deviceTypes[key]
}

// SimTypes returns every supported createSimulator type string.
func SimTypes() []string {
	out := make([]string, 0, len(deviceTypes))
	for _, dt := range deviceTypes {
		out = append(out, dt.SimType)
	}
	return out
}

// IsMatterType reports whether simType is a supported Matter device type.
func IsMatterType(simType string) bool {
	return lookupDeviceType(simType) != nil
}

// luxToMeasured encodes lux into the IlluminanceMeasurement.measuredValue
// logarithmic scale: 10000*log10(lux)+1, min 1.
func luxToMeasured(lux float64) int {
	if lux < 1 {
		return 1
	}
	v := 10000*math.Log10(lux) + 1
	if v < 1 {
		return 1
	}
	if v > 0xFFFE {
		return 0xFFFE
	}
	return int(math.Round(v))
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// pricefeedPeriodLen is the price resolution: the Nordic day-ahead market's
// 15-minute market time unit.
const pricefeedPeriodLen = 15 * time.Minute

// pricefeedForecastPeriods is how far ahead the feed publishes: CommodityPrice's
// limit of 56 forecast entries, 14 hours of quarter-hours.
const pricefeedForecastPeriods = 56

// spotShape is a Nordic day-ahead price profile over the time of day, in hours
// since midnight: cheap at night, a morning peak around 08 and a higher evening
// peak around 18. It stays within roughly [-0.5, 1].
func spotShape(h float64) float64 {
	bump := func(center, width float64) float64 { return math.Exp(-math.Pow((h-center)/width, 2)) }
	return 0.6*bump(8, 1.8) + 1.0*bump(18.5, 2.2) - 0.5*bump(3.5, 2.5)
}

// pricefeedPriceSEK is the price in SEK/kWh for the period that starts at start.
func pricefeedPriceSEK(s *Server, start time.Time) float64 {
	if fixed := s.getF("fixed_sek", -1); fixed >= 0 {
		return fixed
	}
	local := start.Local()
	h := float64(local.Hour()) + float64(local.Minute())/60
	return math.Max(0, s.getF("base_sek", 1)+s.getF("spread_sek", 0.8)*spotShape(h))
}

// pricefeedPeriod is one CommodityPriceStruct: a quarter-hour from start, with
// the price in öre (the currency's decimalPoints 2). Periods end one second
// before the next starts, because the spec requires each entry's start to be
// greater than the previous entry's end.
func pricefeedPeriod(s *Server, start time.Time) map[string]interface{} {
	return map[string]interface{}{
		"periodStart": start.Unix(),
		"periodEnd":   start.Add(pricefeedPeriodLen).Unix() - 1,
		"price":       int64(math.Round(pricefeedPriceSEK(s, start) * 100)),
	}
}

// pricefeedChanges publishes the period at start as the current price and the
// following periods as the forecast.
func pricefeedChanges(s *Server, start time.Time) []AttrChange {
	forecast := make([]map[string]interface{}, 0, pricefeedForecastPeriods)
	for i := 1; i <= pricefeedForecastPeriods; i++ {
		forecast = append(forecast, pricefeedPeriod(s, start.Add(time.Duration(i)*pricefeedPeriodLen)))
	}
	s.setF("published_period_unix", float64(start.Unix()))
	s.setF("price_now_sek", math.Round(pricefeedPriceSEK(s, start)*100)/100)
	return []AttrChange{
		{Cluster: "commodityPrice", Attribute: "currentPrice", Value: pricefeedPeriod(s, start)},
		{Cluster: "commodityPrice", Attribute: "priceForecast", Value: forecast},
	}
}

// evseSetSupply enables or disables charging. A plugged-in car starts when the
// supply is enabled and pauses when it is disabled.
func evseSetSupply(s *Server, enabled bool) {
	s.setBool("supply_enabled", enabled)
	switch session := s.getF("session", 0); {
	case enabled && session == 2:
		s.setF("session", 3)
	case !enabled && session == 3:
		s.setF("session", 2)
	}
}

func toFloat(v interface{}) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case bool:
		return boolToF(x), true
	}
	return 0, false
}

func toBool(v interface{}) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	case string:
		return x == "true" || x == "on" || x == "1"
	}
	return false
}
