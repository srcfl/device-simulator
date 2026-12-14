package profiles

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// GeneratorConfig defines a value generator
type GeneratorConfig struct {
	Type   string                 `json:"type"`
	Config map[string]interface{} `json:"config,omitempty"`
}

// MQTTConfig holds MQTT-specific profile configuration
type MQTTConfig struct {
	BaseTopic         string                 `json:"base_topic"`
	PublishIntervalMs int                    `json:"publish_interval_ms,omitempty"`
	Defaults          map[string]interface{} `json:"defaults,omitempty"`
}

// MDNSConfig holds mDNS advertisement configuration for a profile
type MDNSConfig struct {
	Hostname    string `json:"hostname"`               // e.g. "sid-os" (without .local)
	ServiceType string `json:"service_type,omitempty"` // e.g. "_mqtt._tcp"
}

// OCPPConfig holds OCPP-specific profile configuration
type OCPPConfig struct {
	Version       string            `json:"version"` // "1.6" or "2.0.1"
	Vendor        string            `json:"vendor"`
	Model         string            `json:"model"`
	NumConnectors int               `json:"num_connectors"`
	MaxPowerKW    float64           `json:"max_power_kw"`
	Configuration map[string]string `json:"configuration,omitempty"`
	DefaultStatus string            `json:"default_status,omitempty"`
}

// ModelParams are a device model's timing and quirks. They live with the
// model, which names the device-drivers driver it emulates, so they can
// later come from that driver's field evidence. One simulator may override
// them through its config.
type ModelParams struct {
	// CommandResponseS is how long the device takes to act on an accepted
	// command: a hybrid's battery after an EMS write, an OCPP charger's
	// output after a charging profile.
	CommandResponseS float64 `json:"command_response_s,omitempty"`
	// StartupDelayS is how long a car on an OCPP charger takes to draw
	// after an offer rises from zero.
	StartupDelayS float64 `json:"startup_delay_s,omitempty"`
	// LoadBalancerA is an OCPP charger's own cap per phase, whatever the
	// Central System offers (Easee's load balancer). Zero is none.
	LoadBalancerA float64 `json:"load_balancer_a,omitempty"`
	// SignedPhaseCurrents: a meter's phase currents carry the sign of their
	// phase's power. An SDM630 reports magnitudes.
	SignedPhaseCurrents bool `json:"signed_phase_currents,omitempty"`
}

// Profile defines a device simulation profile
type Profile struct {
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	Protocol        string   `json:"protocol"` // modbus, mqtt, ocpp
	DeviceType      string   `json:"device_type"`
	Categories      []string `json:"categories,omitempty"`        // pv, battery, meter, grid, control, ev, v2x, charger
	EVCCRef         string   `json:"evcc_ref,omitempty"`          // Link to EVCC template
	ZapVerified     bool     `json:"zap_verified,omitempty"`      // True if register map is synced with zap-x firmware
	RegisterSetName string   `json:"register_set_name,omitempty"` // Maps to devices.GetRegisterSet() for native register addresses

	// DriverID is the srcfl/device-drivers driver this model emulates, by
	// its file name without .lua (sungrow, sdm630), or ocpp for FTW's OCPP
	// Central System. Empty for generic models.
	DriverID string       `json:"driver_id,omitempty"`
	Model    *ModelParams `json:"model,omitempty"`

	// Modbus-specific
	Defaults map[uint16]float64 `json:"defaults,omitempty"`

	// MQTT-specific (V2X chargers)
	MQTTConfig *MQTTConfig `json:"mqtt_config,omitempty"`

	// OCPP-specific
	OCPPConfig *OCPPConfig `json:"ocpp_config,omitempty"`

	// mDNS advertisement (optional)
	MDNSConfig *MDNSConfig `json:"mdns_config,omitempty"`

	// Generators work across all protocols
	Generators map[string]GeneratorConfig `json:"generators,omitempty"`
}

// Manager handles profile loading and storage
type Manager struct {
	mu          sync.RWMutex
	profilesDir string
	profiles    map[string]*Profile
	active      string
}

// NewManager creates a new profile manager
func NewManager(profilesDir string) *Manager {
	return &Manager{
		profilesDir: profilesDir,
		profiles:    make(map[string]*Profile),
	}
}

// LoadAll loads all profiles from the profiles directory
func (m *Manager) LoadAll() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	files, err := filepath.Glob(filepath.Join(m.profilesDir, "*.json"))
	if err != nil {
		return fmt.Errorf("failed to glob profiles: %w", err)
	}

	for _, file := range files {
		profile, err := m.loadFile(file)
		if err != nil {
			return fmt.Errorf("failed to load %s: %w", file, err)
		}
		m.profiles[profile.Name] = profile
	}

	return nil
}

func (m *Manager) loadFile(path string) (*Profile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var profile Profile
	if err := json.Unmarshal(data, &profile); err != nil {
		return nil, err
	}

	return &profile, nil
}

// Params returns the profile's model parameters, zero when it has none.
func (p *Profile) Params() ModelParams {
	if p == nil || p.Model == nil {
		return ModelParams{}
	}
	return *p.Model
}

// ForDriver returns the first profile, by name, that emulates the
// device-drivers driver id, or nil.
func (m *Manager) ForDriver(id string) *Profile {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var best *Profile
	for _, p := range m.profiles {
		if p.DriverID == id && (best == nil || p.Name < best.Name) {
			best = p
		}
	}
	return best
}

// Get returns a profile by name
func (m *Manager) Get(name string) *Profile {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.profiles[name]
}

// List returns all profile names sorted alphabetically
func (m *Manager) List() []ProfileInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var list []ProfileInfo
	for _, p := range m.profiles {
		list = append(list, ProfileInfo{
			Name:        p.Name,
			Description: p.Description,
			Protocol:    p.Protocol,
			DeviceType:  p.DeviceType,
			ZapVerified: p.ZapVerified,
			DriverID:    p.DriverID,
		})
	}

	// Sort by name for consistent ordering
	sort.Slice(list, func(i, j int) bool {
		return list[i].Name < list[j].Name
	})

	return list
}

// ListByProtocol returns profiles filtered by protocol
func (m *Manager) ListByProtocol(protocol string) []ProfileInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var list []ProfileInfo
	for _, p := range m.profiles {
		// Match exact protocol, or include profiles with empty protocol for modbus (backwards compatibility)
		matches := p.Protocol == protocol || (protocol == "modbus" && p.Protocol == "")
		if matches {
			list = append(list, ProfileInfo{
				Name:        p.Name,
				Description: p.Description,
				Protocol:    p.Protocol,
				DeviceType:  p.DeviceType,
				ZapVerified: p.ZapVerified,
			})
		}
	}

	sort.Slice(list, func(i, j int) bool {
		return list[i].Name < list[j].Name
	})

	return list
}

// ListByProtocolAndCategory returns profiles filtered by protocol and category
func (m *Manager) ListByProtocolAndCategory(protocol string, category string) []ProfileInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var list []ProfileInfo
	for _, p := range m.profiles {
		// Match protocol
		protocolMatches := p.Protocol == protocol || (protocol == "modbus" && p.Protocol == "")
		if !protocolMatches {
			continue
		}

		// Match category - profile must have ONLY this category (meter-only profiles)
		categoryMatches := false
		if len(p.Categories) == 1 && p.Categories[0] == category {
			categoryMatches = true
		}
		if !categoryMatches {
			continue
		}

		list = append(list, ProfileInfo{
			Name:        p.Name,
			Description: p.Description,
			Protocol:    p.Protocol,
			DeviceType:  p.DeviceType,
			ZapVerified: p.ZapVerified,
			DriverID:    p.DriverID,
		})
	}

	sort.Slice(list, func(i, j int) bool {
		return list[i].Name < list[j].Name
	})

	return list
}

// ProfileInfo is a summary of a profile
type ProfileInfo struct {
	DriverID    string `json:"driver_id,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Protocol    string `json:"protocol"`
	DeviceType  string `json:"device_type"`
	ZapVerified bool   `json:"zap_verified,omitempty"`
}

// Save saves a profile to disk
func (m *Manager) Save(profile *Profile) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	data, err := json.MarshalIndent(profile, "", "  ")
	if err != nil {
		return err
	}

	path := filepath.Join(m.profilesDir, profile.Name+".json")
	if err := os.WriteFile(path, data, 0644); err != nil {
		return err
	}

	m.profiles[profile.Name] = profile
	return nil
}

// SetActive sets the active profile
func (m *Manager) SetActive(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.profiles[name]; !ok {
		return fmt.Errorf("profile %s not found", name)
	}
	m.active = name
	return nil
}

// GetActive returns the active profile
func (m *Manager) GetActive() *Profile {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.active == "" {
		return nil
	}
	return m.profiles[m.active]
}

// GetActiveName returns the name of the active profile
func (m *Manager) GetActiveName() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.active
}

// EmbeddedProfiles contains built-in profiles for common device types
var EmbeddedProfiles = map[string]*Profile{
	"sungrow-hybrid": {
		Name:            "sungrow-hybrid",
		DriverID:        "sungrow",
		Model:           &ModelParams{CommandResponseS: 2}, // the battery follows an EMS write about 2 s later
		Description:     "Sungrow SH Series Hybrid Inverter",
		Protocol:        "modbus",
		DeviceType:      "sungrow",
		Categories:      []string{"pv", "battery", "meter", "grid", "control"},
		EVCCRef:         "https://github.com/evcc-io/evcc/blob/master/templates/definition/meter/sungrow-hybrid.yaml",
		ZapVerified:     true,
		RegisterSetName: "sungrow",
		Defaults: map[uint16]float64{
			5016:  0,     // PV Power
			13021: 0,     // Battery Power
			13022: 50,    // Battery SoC
			5600:  0,     // Meter Power
			13052: 500,   // Load Power
			13049: 0,     // Grid Mode (Self-consumption)
			13050: 204,   // Stop command
			13073: 10000, // PV Command
			33046: 5,     // Max Charge (5kW)
			33047: 5,     // Max Discharge (5kW)
			5740:  230,   // Meter L1 Voltage (230V)
			5741:  230,   // Meter L2 Voltage (230V)
			5742:  230,   // Meter L3 Voltage (230V)
			13019: 48,    // Battery Voltage (48V)
			13024: 25,    // Battery Temperature (25°C)
			5007:  35,    // Inside Temperature (35°C)
		},
		Generators: map[string]GeneratorConfig{
			"solar_radiance": {
				Type: "daynight",
				Config: map[string]interface{}{
					"peak_power":   5000.0,
					"sunrise_hour": 6.0,
					"sunset_hour":  20.0,
				},
			},
			"load": {
				Type: "schedule",
				Config: map[string]interface{}{
					"base_load": 500.0,
					"schedule": []map[string]interface{}{
						{"hour_start": 7, "hour_end": 9, "load": 2000},
						{"hour_start": 17, "hour_end": 22, "load": 3000},
					},
				},
			},
		},
	},
	"solis-hybrid": {
		Name:            "solis-hybrid",
		DriverID:        "solis",
		Description:     "Solis Hybrid Inverter",
		Protocol:        "modbus",
		DeviceType:      "solis",
		Categories:      []string{"pv", "battery", "meter", "grid", "control"},
		ZapVerified:     true,
		RegisterSetName: "solis",
		Defaults: map[uint16]float64{
			33057: 0,    // PV Power
			33149: 0,    // Battery Power
			33139: 60,   // Battery SoC
			33130: 0,    // Meter Power
			33147: 400,  // Load Power
			33282: 50,   // Grid Frequency (50.00 Hz, scale 0.01)
			33093: 250,  // Inverter Temperature (25.0°C, scale 0.1)
			33096: 250,  // Battery Temperature (25.0°C, scale 0.1)
			33251: 2300, // Grid Voltage L1 (230.0V, scale 0.1)
			33253: 2300, // Grid Voltage L2 (230.0V, scale 0.1)
			33255: 2300, // Grid Voltage L3 (230.0V, scale 0.1)
		},
	},
	"solaredge": {
		Name:            "solaredge",
		DriverID:        "solaredge",
		Description:     "SolarEdge Inverter with StorEdge",
		Protocol:        "modbus",
		DeviceType:      "solaredge",
		Categories:      []string{"pv", "battery", "meter", "grid"},
		EVCCRef:         "https://github.com/evcc-io/evcc/blob/master/templates/definition/meter/solaredge.yaml",
		ZapVerified:     true,
		RegisterSetName: "solaredge",
		Defaults: map[uint16]float64{
			40083: 0,    // AC Power (pv_power)
			62852: 55,   // Battery SoC
			62836: 0,    // Battery Power
			40206: 0,    // Meter Power
			40085: 5000, // Grid Frequency (50.00 Hz)
		},
	},
	"sma-tripower": {
		Name:            "sma-tripower",
		DriverID:        "sma",
		Description:     "SMA Sunny Tripower Inverter",
		Protocol:        "modbus",
		DeviceType:      "sma",
		Categories:      []string{"pv", "battery", "meter", "grid"},
		EVCCRef:         "https://github.com/evcc-io/evcc/blob/master/templates/definition/meter/sma-tripower.yaml",
		ZapVerified:     true,
		RegisterSetName: "sma",
		Defaults: map[uint16]float64{
			30775: 0,  // PV Power
			30845: 70, // Battery SoC
			30847: 0,  // Battery Power
			30865: 0,  // Meter Power
			30803: 50, // Grid Frequency (50.00 Hz, scale 0.01)
		},
	},
	"huawei-sun2000": {
		Name:            "huawei-sun2000",
		DriverID:        "huawei",
		Description:     "Huawei SUN2000 Hybrid Inverter",
		Protocol:        "modbus",
		DeviceType:      "huawei",
		Categories:      []string{"pv", "battery", "meter", "grid", "control"},
		EVCCRef:         "https://github.com/evcc-io/evcc/blob/master/templates/definition/meter/huawei-sun2000.yaml",
		ZapVerified:     true,
		RegisterSetName: "huawei",
		Defaults: map[uint16]float64{
			32064: 0,   // PV Power
			37001: 0,   // Battery Power
			37004: 65,  // Battery SoC (65.0%, scale 0.1)
			37113: 0,   // Meter Power
			32089: 700, // Load Power
			32085: 50,  // Grid Frequency (50.00 Hz, scale 0.01)
		},
	},
	"fronius-gen24": {
		Name:            "fronius-gen24",
		DriverID:        "fronius",
		Description:     "Fronius GEN24 Plus Hybrid",
		Protocol:        "modbus",
		DeviceType:      "fronius",
		Categories:      []string{"pv", "battery", "meter", "grid"},
		EVCCRef:         "https://github.com/evcc-io/evcc/blob/master/templates/definition/meter/fronius.yaml",
		ZapVerified:     true,
		RegisterSetName: "fronius",
		Defaults: map[uint16]float64{
			40107: 0,    // PV Power (AC Power)
			40321: 45,   // Battery SoC
			40323: 0,    // Battery Power
			40100: 0,    // Meter Power
			40109: 5000, // Grid Frequency (50.00 Hz)
		},
	},
	"deye-hybrid": {
		Name:            "deye-hybrid",
		DriverID:        "deye",
		Description:     "Deye Hybrid Inverter",
		Protocol:        "modbus",
		DeviceType:      "deye",
		Categories:      []string{"pv", "battery", "meter", "grid", "control"},
		ZapVerified:     true,
		RegisterSetName: "deye",
		Defaults: map[uint16]float64{
			672: 0,   // PV Power
			590: 0,   // Battery Power
			588: 80,  // Battery SoC
			619: 0,   // Meter Power
			653: 450, // Load Power
			79:  50,  // Grid Frequency (50.00 Hz, scale 0.01)
		},
	},
	"pixii-powershaper": {
		Name:            "pixii-powershaper",
		DriverID:        "pixii",
		Description:     "Pixii PowerShaper 2 (Battery Only)",
		Protocol:        "modbus",
		DeviceType:      "pixii",
		Categories:      []string{"battery", "meter", "control"},
		ZapVerified:     true,
		RegisterSetName: "pixii",
		Defaults: map[uint16]float64{
			40168: 0,    // Battery Power
			40132: 50,   // Battery SoC
			40188: 0,    // Meter Power
			40187: 5000, // Grid Frequency (50.00 Hz)
		},
	},
	"ferroamp-energyhub": {
		Name:        "ferroamp-energyhub",
		DriverID:    "ferroamp_modbus",
		Description: "FerroAmp EnergyHub",
		Protocol:    "modbus",
		DeviceType:  "ferroamp",
		Categories:  []string{"pv", "battery", "meter", "grid", "control"},
		Defaults: map[uint16]float64{
			5016:  0,
			13022: 55,
			5600:  0,
			13052: 1000,
		},
	},
	"sdm630": {
		Name:            "sdm630",
		DriverID:        "sdm630",
		Description:     "Eastron SDM630 Energy Meter (Meter Only)",
		Protocol:        "modbus",
		DeviceType:      "sdm630",
		Categories:      []string{"meter"},
		EVCCRef:         "https://github.com/evcc-io/evcc/blob/master/templates/definition/meter/sdm.yaml",
		ZapVerified:     true,
		RegisterSetName: "sdm630",
		Defaults: map[uint16]float64{
			// SDM630 registers (F32, Big Endian, Input Registers FC 0x04)
			0:  230.0, // L1 Voltage (V)
			2:  230.0, // L2 Voltage (V)
			4:  230.0, // L3 Voltage (V)
			6:  0.0,   // L1 Current (A)
			8:  0.0,   // L2 Current (A)
			10: 0.0,   // L3 Current (A)
			12: 0.0,   // L1 Power (W)
			14: 0.0,   // L2 Power (W)
			16: 0.0,   // L3 Power (W)
			52: 0.0,   // Total System Power (W)
			70: 50.0,  // Frequency (Hz)
			72: 100.0, // Import Energy (kWh)
			74: 50.0,  // Export Energy (kWh)
		},
		Generators: map[string]GeneratorConfig{
			"load": {
				Type: "sine",
				Config: map[string]interface{}{
					"amplitude": 1000.0,
					"offset":    1500.0,
					"period":    24.0,
				},
			},
		},
	},
	"fronius-smart-meter": {
		Name:            "fronius-smart-meter",
		DriverID:        "fronius_smart_meter",
		Description:     "Fronius Smart Meter TS 65A-3 (SunSpec)",
		Protocol:        "modbus",
		DeviceType:      "fronius",
		Categories:      []string{"meter"},
		ZapVerified:     true,
		RegisterSetName: "fronius-smart-meter",
		Defaults: map[uint16]float64{
			40074: 0.0,   // L1 Current (A)
			40076: 0.0,   // L2 Current (A)
			40078: 0.0,   // L3 Current (A)
			40086: 230.0, // L1 Voltage (V)
			40088: 230.0, // L2 Voltage (V)
			40090: 230.0, // L3 Voltage (V)
			40092: 0.0,   // AC Power (W)
			40094: 50.0,  // Frequency (Hz)
		},
	},
	"residential-5kw": {
		Name:        "residential-5kw",
		Description: "Typical 5kW Residential System",
		Protocol:    "modbus",
		DeviceType:  "generic",
		Categories:  []string{"pv", "battery", "meter", "grid", "control"},
		Defaults: map[uint16]float64{
			5016:  0,
			13021: 0,
			13022: 50,
			5600:  0,
			13052: 500,
			33046: 5,
			33047: 5,
		},
		Generators: map[string]GeneratorConfig{
			"solar_radiance": {
				Type: "daynight",
				Config: map[string]interface{}{
					"peak_power":   5000.0,
					"sunrise_hour": 6.0,
					"sunset_hour":  20.0,
					"noise":        5.0,
				},
			},
			"load": {
				Type: "schedule",
				Config: map[string]interface{}{
					"base_load": 400.0,
					"schedule": []map[string]interface{}{
						{"hour_start": 6, "hour_end": 8, "load": 1500},
						{"hour_start": 17, "hour_end": 22, "load": 2500},
					},
				},
			},
		},
	},
	"commercial-50kw": {
		Name:        "commercial-50kw",
		Description: "50kW Commercial System",
		Protocol:    "modbus",
		DeviceType:  "generic",
		Categories:  []string{"pv", "battery", "meter", "grid", "control"},
		Defaults: map[uint16]float64{
			5016:  0,
			13021: 0,
			13022: 60,
			5600:  0,
			13052: 5000,
			33046: 5000,
			33047: 5000,
		},
		Generators: map[string]GeneratorConfig{
			"solar_radiance": {
				Type: "daynight",
				Config: map[string]interface{}{
					"peak_power":   50000.0,
					"sunrise_hour": 6.0,
					"sunset_hour":  20.0,
				},
			},
			"load": {
				Type: "schedule",
				Config: map[string]interface{}{
					"base_load": 2000.0,
					"schedule": []map[string]interface{}{
						{"hour_start": 8, "hour_end": 18, "load": 15000},
					},
				},
			},
		},
	},
	"default": {
		Name:        "default",
		Description: "Default profile (all registers)",
		Protocol:    "modbus",
		DeviceType:  "generic",
		Categories:  []string{"pv", "battery", "meter", "grid", "control"},
		Defaults:    map[uint16]float64{},
	},

	// V2X Charger profiles (MQTT)
	"ambibox": {
		Name:        "ambibox",
		DriverID:    "ambibox_v2x",
		Description: "Ambibox V2X Bidirectional Charger",
		Protocol:    "mqtt",
		DeviceType:  "ambibox",
		Categories:  []string{"ev", "v2x", "bidirectional"},
		ZapVerified: true,
		MQTTConfig: &MQTTConfig{
			BaseTopic:         "device/evCharger/0",
			PublishIntervalMs: 1000,
			Defaults: map[string]interface{}{
				"sessionState":      "PAUSED",
				"controlMode":       "CONTROLLABLE",
				"evConnected":       false,
				"chargeProtocol":    "CCS",
				"powerAc":           float64(0),
				"powerDc":           float64(0),
				"currentAc1":        float64(0),
				"currentAc2":        float64(0),
				"currentAc3":        float64(0),
				"voltageAc1":        float64(230),
				"voltageAc2":        float64(230),
				"voltageAc3":        float64(230),
				"frequency":         float64(50),
				"soc":               float64(50),
				"chargePowerMax":    float64(11000),
				"dischargePowerMax": float64(11000),
				"chargePowerMin":    float64(1400),
				"dischargePowerMin": float64(1400),
				"energyAcImport":    float64(0),
				"energyAcExport":    float64(0),
			},
		},
		MDNSConfig: &MDNSConfig{
			Hostname:    "sid-os",
			ServiceType: "_mqtt._tcp",
		},
	},

	// OCPP Charger profiles
	"ocpp-charger": {
		Name:        "ocpp-charger",
		DriverID:    "ocpp",
		Description: "Generic OCPP EV Charger (1.6 or 2.0.1)",
		Protocol:    "ocpp",
		DeviceType:  "ocpp-charger",
		Categories:  []string{"ev", "charger"},
		OCPPConfig: &OCPPConfig{
			Version:       "1.6",
			Vendor:        "SimulatorCo",
			Model:         "SimCharger-22",
			NumConnectors: 2,
			MaxPowerKW:    22,
			Configuration: map[string]string{
				"HeartbeatInterval":        "60",
				"MeterValueSampleInterval": "30",
				"NumberOfConnectors":       "2",
			},
			DefaultStatus: "Available",
		},
	},

	// Charge Amps DAWN
	"chargeamps-dawn": {
		Name:        "chargeamps-dawn",
		DriverID:    "ocpp",
		Description: "Charge Amps DAWN (7.7kW, 3-phase)",
		Protocol:    "ocpp",
		DeviceType:  "chargeamps",
		Categories:  []string{"ev", "charger"},
		OCPPConfig: &OCPPConfig{
			Version:       "1.6",
			Vendor:        "Charge Amps",
			Model:         "DAWN",
			NumConnectors: 1,
			MaxPowerKW:    7.7,
			Configuration: map[string]string{
				"HeartbeatInterval":                       "60",
				"MeterValueSampleInterval":                "30",
				"NumberOfConnectors":                      "1",
				"ConnectorSwitch3to1PhaseSupported":       "false",
				"ChargingScheduleAllowedChargingRateUnit": "Current",
				"SupportedFeatureProfiles":                "Core,SmartCharging,RemoteTrigger,LocalAuthListManagement",
			},
			DefaultStatus: "Available",
		},
	},
}

// InitEmbedded adds embedded profiles to the manager
func (m *Manager) InitEmbedded() {
	m.mu.Lock()
	defer m.mu.Unlock()

	for name, profile := range EmbeddedProfiles {
		m.profiles[name] = profile
	}
}
