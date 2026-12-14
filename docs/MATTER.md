# Matter Support

The simulator can emulate **commissionable Matter devices** — real Matter nodes you can
pair into Home Assistant, Apple Home, or Google Home and control like physical hardware.
Under the hood it uses [matter.js](https://github.com/matter-js/matter.js)
(`@matter/main` v0.18.2, Matter 1.6.1), the reference JavaScript implementation of the
Matter standard.

## Requirements

Matter support needs **Node.js v20.19+ or v22.13+ installed on the host** (the range matter.js 0.18 supports;
Node 21 is excluded). Release builds carry matter.js and all its dependencies inside the
binary and extract them automatically. A build from source without `-tags matter_bundle`
installs them once with `npm ci` from the pinned lockfile, which needs npm and network the
first time. If Node is not found, Matter is disabled gracefully: the
rest of the simulator works normally, `GET /api/matter/status` reports why Matter is
unavailable, and the UI hides the Matter device buttons.

## Device types

| Type (`POST /api/simulators`) | Emulates | Matter clusters |
|---|---|---|
| `matter_tempsensor` | Temperature sensor | TemperatureMeasurement |
| `matter_lightsensor` | Light (illuminance) sensor | IlluminanceMeasurement |
| `matter_smartplug` | Smart plug with energy metering | OnOff, ElectricalPowerMeasurement, ElectricalEnergyMeasurement |
| `matter_evse` | EV charger (EVSE) | EnergyEvse (+Mode), ElectricalPowerMeasurement, ElectricalEnergyMeasurement |
| `matter_thermostat` | Room thermostat | Thermostat (Heating, Cooling, AutoMode) |
| `matter_heatpump` | Heat pump with energy metering | Thermostat, ElectricalPowerMeasurement, ElectricalEnergyMeasurement |
| `matter_dishwasher` | Dishwasher | OperationalState |
| `matter_laundrywasher` | Washing machine | OperationalState |
| `matter_sitemeter` | The site's electricity meter at the grid connection (Electrical Meter, 0x0514) | ElectricalPowerMeasurement, ElectricalEnergyMeasurement (imported + exported) |
| `matter_pricefeed` | Electricity price broadcaster (Electrical Energy Tariff, 0x0513) | CommodityPrice (Forecasting) |

Each device is a full Matter node on its own UDP port (5540+ by default) with a unique,
stable **manual pairing code** and **`MT:` QR payload**.

## Matter versions and what the spec requires

Every device runs on matter.js 0.18.2 and speaks the **Matter 1.6.1** data model. A
device type is older than that: "Since" is the Matter release that introduced it, so a
controller must support at least that release to recognise it. *Required* is what the
spec makes mandatory for the device type; *optional, not simulated* is what the spec
allows but the simulator leaves out, so a controller must not count on it. Cluster
features are in brackets.

| Type | Device type (ID, revision) | Since | Required by the spec, as simulated | Optional, not simulated |
|---|---|---|---|---|
| `matter_tempsensor` | Temperature Sensor (0x0302, rev 3) | 1.0 | Identify, TemperatureMeasurement | ThermostatUserInterfaceConfiguration |
| `matter_lightsensor` | Light Sensor (0x0106, rev 4) | 1.0 | Identify, IlluminanceMeasurement | — |
| `matter_smartplug` | On/Off Plug-in Unit (0x010A, rev 5) + Electrical Sensor (0x0510) | 1.0; Electrical Sensor 1.3 | Identify, Groups, ScenesManagement, OnOff [Lighting: `OnWithTimedOff`, `StartUpOnOff`]; PowerTopology [Node], ElectricalPowerMeasurement [AC], ElectricalEnergyMeasurement [Imported, Cumulative] | LevelControl |
| `matter_evse` | EVSE (0x050C, rev 2) + Electrical Sensor + Power Source (0x0011) + Device Energy Management (0x050D) | 1.3 | EnergyEvse [ChargingPreferences: `SetTargets`, `GetTargets`, `ClearTargets`], EnergyEvseMode; PowerSource [Wired]; DeviceEnergyManagement [PowerForecastReporting]; PowerTopology, ElectricalPowerMeasurement, ElectricalEnergyMeasurement | Identify, TemperatureMeasurement; EnergyEvse [SoCReporting, PlugAndCharge, RFID, V2X]; a published forecast (Forecast is null) |
| `matter_thermostat` | Thermostat (0x0301, rev 7) | 1.0 | Identify, Thermostat [Heating, Cooling, AutoMode] | Groups, EnergyPreference, ThermostatUserInterfaceConfiguration; Thermostat [Occupancy, Setback, Presets, Schedules, Events, ThermostatSuggestions] |
| `matter_heatpump` | Heat Pump (0x0309, rev 1) + Electrical Sensor + Power Source + Device Energy Management; endpoint 2: Thermostat (0x0301) | 1.4 | Descriptor [TagList]; PowerSource [Wired]; DeviceEnergyManagement [PowerAdjustment: `PowerAdjustRequest`, `CancelPowerAdjustRequest`, start and end events]; PowerTopology, ElectricalPowerMeasurement (with Voltage and ActiveCurrent); endpoint 2: Thermostat [Heating, Cooling, AutoMode], UserLabel, Descriptor [TagList] | Identify; Temperature Sensor and Water Heater as composed device types |
| `matter_dishwasher` | Dishwasher (0x0075, rev 2) | 1.2 | OperationalState | Identify, OnOff, TemperatureControl, DishwasherMode, DishwasherAlarm |
| `matter_laundrywasher` | Laundry Washer (0x0073, rev 2) | 1.2 | OperationalState | Identify, OnOff, TemperatureControl, LaundryWasherMode, LaundryWasherControls |
| `matter_sitemeter` | Electrical Meter (0x0514, rev 1) + Electrical Sensor | 1.5 | ElectricalPowerMeasurement [AC], ElectricalEnergyMeasurement [Imported, Exported, Cumulative]; PowerTopology [Node] | CommodityMetering (provisional in 1.6.1) |
| `matter_pricefeed` | Electrical Energy Tariff (0x0513, rev 1) | 1.5 | Descriptor [TagList], CommodityPrice [Forecasting] | CommodityTariff, ElectricalGridConditions |

**Every device meets its device type.** `node _selftest.mjs` fails when matter.js's own
device-type conformance check reports a violation, so CI keeps it that way. What a
controller can do with the two energy devices:

- **EVSE:** `EnableCharging` and `Disable` drive the Go charger; `SetTargets` stores a
  weekday schedule of departure times with a target SoC or energy, `GetTargets` returns it
  and `ClearTargets` empties it. The schedules live in memory for the simulator's run and
  show as `charging_targets` in the device state; the simulated car does not follow them.
- **Heat pump:** `PowerAdjustRequest` caps the compressor's electrical power for the
  duration asked (60 s to 6 h, 0 to 3 kW) and sets `esaState` to PowerAdjustActive; it ends
  on expiry or `CancelPowerAdjustRequest`, with a PowerAdjustEnd event that carries the
  energy used. A request outside PowerAdjustCapability, or while the owner opted out, gets
  `CONSTRAINT_ERROR`.

`node _clusterdoc.mjs` in `internal/matter/bridge` prints the data behind this table, from
the running devices and matter.js's model of the spec, so the table can be checked after a
change. "Since" comes from the Matter release notes and is not in the model.

## Quick start

```bash
# 1. Check Matter is available (Node.js detected)
curl http://localhost:8762/api/matter/status

# 2. Create a device
curl -X POST http://localhost:8762/api/simulators -d '{"type": "matter_smartplug"}'
# → {"id": 3, ...}

# 3. Start the simulation loop (drives the built-in physics, 1 tick/second)
curl -X POST http://localhost:8762/api/simulators/3/automation/start

# 4. Read the pairing code and QR payload
curl http://localhost:8762/api/simulators/3
# → state.pairing_code = "3497-011-2332", state.qr = "MT:..."

# 5. Commission it into your controller (see "Pairing into real ecosystems" below),
#    then control it:
curl -X POST http://localhost:8762/api/simulators/3/state -d '{"key": "on", "value": true}'
```

In the web UI / desktop app the same flow is point-and-click: the Matter buttons appear
in the *Add Simulator* panel when Node.js is detected.

## Controlling devices

`POST /api/simulators/{id}/state` with a JSON body `{"key": "...", "value": ...}`:

| Type | Key | Effect |
|---|---|---|
| `matter_tempsensor` | `temperature_c` | Override the reported temperature (°C) |
| | `auto` | Resume the automatic diurnal curve |
| `matter_lightsensor` | `lux` | Override the reported illuminance |
| | `auto` | Resume the automatic daylight curve |
| `matter_smartplug` | `on` (bool) | Switch the plug on/off |
| | `load_w` | Set the connected load in watts (default 200) |
| `matter_evse` | `plugged` (bool) | Plug in / unplug the EV (unplugging resets session energy) |
| | `charging` (bool) | Start/stop the charging session |
| | `max_current_a` | Charge current in amps (default 32) |
| `matter_thermostat`, `matter_heatpump` | `heating_setpoint_c` | Occupied heating setpoint (°C) |
| | `cooling_setpoint_c` | Occupied cooling setpoint (°C) |
| | `system_mode` | Matter SystemMode enum: 0=Off, 1=Auto, 3=Cool, 4=Heat |
| `matter_dishwasher`, `matter_laundrywasher` | `start` | Start a cycle (90 min / 120 min) |
| | `stop` | Abort the running cycle |
| `matter_sitemeter` | `power_w` | Net power at the grid connection, positive import (on a site, the site sets it every tick) |
| `matter_pricefeed` | `price_sek` | Fix the price in SEK/kWh for every quarter-hour; `null` returns to the daily curve |
| | `base_sek`, `spread_sek` | Shape the daily curve (default 1.00 and 0.80 SEK/kWh) |

## Built-in behavior (automation)

Each device ships with physics that emulate it being used. A device in a site runs them
on the site's clock while the site's simulation runs. A device outside a site runs them in
its own automation loop: start it with `POST /api/simulators/{id}/automation/start`. It is
**not running by default** when such a device is created. Either way, the device takes one
physics step and updates its Matter attributes once per simulated second:

- **Temperature sensor** — diurnal sine wave (20 °C ± 6 °C, warmest mid-afternoon).
- **Light sensor** — daylight curve from sunrise (06:00) to sunset (20:00), peaking at
  50 000 lux; dark at night.
- **Smart plug** — off until switched on; while on it draws the configured `load_w`
  with a small ripple and integrates the energy counter.
- **EVSE** — idle until an EV is `plugged` in and `charging` starts; then it charges at
  `max_current_a` × 230 V (default ≈ 7.4 kW), reporting session energy
  (`sessionEnergyCharged`) and lifetime energy. A controller can drive it too; see
  [EVSE commands from a controller](#evse-commands-from-a-controller).
- **Thermostat** — a first-order thermal model: the room drifts toward ambient and is
  heated/cooled toward the setpoints; `thermostatRunningState` reflects activity.
- **Heat pump** — the same thermal model against a cold (5 °C) ambient; while running
  it draws thermal power ÷ COP (≈ 1.1 kW) and integrates energy.
- **Dishwasher / washing machine** — after `start`, `operationalState` = Running and
  `countdownTime` counts down the cycle; the device stops itself when done.
  *(These two do not report power/energy yet.)*
- **Site meter** — on a site, it reports the site's net power at the grid connection,
  the same value the site's Modbus meters report: house load, PV, battery and every
  member device, Matter plugs, chargers and heat pumps included. Positive is import,
  negative export. It integrates imported and exported energy on the site's clock. It
  measures the site and adds no load of its own.
- **Price feed** — publishes prices in 15-minute periods, the Nordic day-ahead market's
  resolution: the current quarter-hour's price and a forecast of 56 quarter-hours (14 hours,
  CommodityPrice's maximum), in öre/kWh (SEK, 2 decimals). It publishes once per
  quarter-hour on the real clock, so devices can compare the periods with their own
  clocks. The default curve is a Nordic day-ahead shape: cheap at night, a morning peak
  around 08 and a higher evening peak around 18.

### Energy reporting

Smart plug, EVSE, and heat pump expose the standard Matter metering clusters
(`ElectricalPowerMeasurement`: active power, RMS voltage/current;
`ElectricalEnergyMeasurement`: cumulative imported energy). A commissioned controller —
e.g. the Home Assistant energy dashboard — sees live power and a monotonically
increasing energy counter while the simulation runs.

### External control is bidirectional

Changes made from a paired controller flow back into the simulation. Toggle the plug
from Apple Home and the simulator's `on` state (and therefore power draw and energy
accrual) follows; change a thermostat setpoint from Home Assistant and the thermal
model heats toward the new target. The Go simulation is the source of truth, so the
UI/API and the Matter fabric always agree.

### EVSE commands from a controller

The EVSE accepts the Matter `EnergyEvse` commands an energy manager sends:

| Command | Effect in the simulation |
|---|---|
| `EnableCharging(chargingEnabledUntil, minimumChargeCurrent, maximumChargeCurrent)` | Supply enabled; a plugged-in EV starts charging at `maximumChargeCurrent`, capped at the charger's 32 A. Below 6 A (IEC 61851) the EV pauses. `minimumChargeCurrent` above `maximumChargeCurrent` is rejected with `CONSTRAINT_ERROR`. |
| `Disable()` | Supply disabled; a charging EV pauses and the UI's `charging` toggle is refused until a controller enables it again. |

`chargingEnabledUntil` is a deadline on the real clock, even when the site runs
simulated time: when it passes, the charger disables itself and reports
`supplyState` = Disabled. `null` means no deadline.

### Electricity price for the fabric

The price feed is a Matter 1.6.1 **Electrical Energy Tariff** (device type `0x0513`,
Device Library §14.7) with the **Commodity Price** cluster (§9.9 of the Application
Cluster spec). Any device or controller in the fabric reads `currentPrice` and
`priceForecast` (or subscribes to them) to schedule around the price, and may call
`GetDetailedPriceRequest`. `GetDetailedForecastRequest` is not offered: it is a
large-message command that needs TCP, and these nodes speak UDP.

The endpoint is tagged as the spec's basic tariff: ElectricalEnergy (mandatory), Grid,
Import, AC, Current.

## Pairing into real ecosystems

Simulated devices use the CSA **test Vendor ID `0xFFF1`** and a test Product ID. These
are not registered in the production Distributed Compliance Ledger (DCL), so
controllers that only accept certified devices will reject them:

- **Home Assistant** — enable the Matter Server's **test / Test-Net DCL** option
  ("allow non-certified/test devices"), then pair with the manual pairing code or QR.
- **Apple Home / Google Home** — accept the "uncertified accessory" warning; some
  production builds refuse test VIDs entirely, so a developer/test controller
  (Home Assistant, chip-tool) is the most reliable choice.

Commissioning requires the controller to reach the device via **LAN multicast (mDNS)**.
This works in desktop mode and with Docker *host* networking; under Docker's default
bridge networking the devices won't be discoverable.

## Persistence

Fabric credentials are stored per device under the Matter storage root (see
`MATTER_STORAGE_ROOT` below), so **commissioning survives app restarts** — a paired
device reconnects to its fabric without re-pairing. Pairing codes are derived
deterministically from the simulator id, so they are stable across restarts too.
Deleting a simulator currently keeps its storage; delete the device's folder under the
storage root to force a factory-fresh pairing.

## Environment variables

| Variable | Default | Description |
|---|---|---|
| `MATTER_BASE_PORT` | 5540 | First UDP operational port for Matter devices |
| `MATTER_NODE_PATH` | auto-detected | Explicit path to the `node` binary |
| `MATTER_STORAGE_ROOT` | `<user config dir>/Device Simulator/matter` | Fabric/credential storage root |
| `MATTER_LOG_LEVEL` | notice | Bridge log level (debug/info/notice/warn/error/fatal) |

## How it works (architecture)

matter.js is a Node.js library, while the simulator is a single Go binary — so Matter
support is built as a **supervised Node.js bridge**:

```
Go (simulator)                          Node.js (bridge, spawned child)
├── internal/matter/manager.go  ──────▶ internal/matter/bridge/index.mjs
│     spawns/supervises one Node        one matter.js ServerNode per device,
│     process for all devices           each on its own UDP port
├── internal/matter/server.go           NDJSON RPC over stdin/stdout
│     per-device adapter; physics       (stderr carries logs)
│     live here in Go
└── internal/matter/devicetypes.go
      per-type defaults, physics,
      control keys
```

- The bridge program and its `package-lock.json` are **embedded in the Go binary** and
  extracted to a per-user cache directory on first use. Release builds
  (`-tags matter_bundle`) also embed `node_modules.tgz`, which CI builds from the lockfile
  with `npm ci`, so the host needs only Node. Other builds run `npm ci` into the cache
  once. Nothing built from the lockfile is committed.
- One Node process hosts all Matter devices. It is started lazily with the first
  device, auto-restarted with backoff if it crashes, and every live device is
  **replayed** into the new process (persisted storage means commissioning survives).
- Device physics (temperatures, power, cycles) are computed **in Go**; the bridge is a
  thin Matter protocol shim. Go pushes attribute changes down each tick, and
  controller-initiated writes come back as events.

## Development

```bash
# Unit tests (no Node.js required — bridge is faked in-process)
go test ./internal/matter/...

# Real-Node tests: every device type boots, a matter.js controller commissions the
# EVSE and drives it, reads the site meter and the price feed, and runs the Go
# integration suite (skipped if Node is absent)
make test-matter

# Build node_modules.tgz from the lockfile and embed it, as a release does
make vendor-matter && go build -tags matter_bundle ./cmd/simulator

# After changing bridge/package.json: run `npm install` in internal/matter/bridge
# and commit package.json + package-lock.json
```

A live-verified reference of the matter.js APIs the bridge relies on is kept in
[`internal/matter/bridge/API_REFERENCE.md`](../internal/matter/bridge/API_REFERENCE.md).
