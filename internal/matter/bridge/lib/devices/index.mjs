// Device-type factories. buildDevice() constructs a matter.js ServerNode for
// the requested device type and returns a uniform handle that the registry
// drives. The Go side owns all physics; here we only expose the right Matter
// clusters and translate attribute writes/reads.
//
// Verified against @matter/main@0.18.2 — see ../../API_REFERENCE.md.

import '../log.mjs'; // pins matter.js logging to stderr (keeps stdout NDJSON-clean)
import {
  ServerNode, Endpoint, Environment, VendorId,
  PowerSourceTag, CommodityTariffFlowTag, ElectricalMeasurementTag, CommodityTariffChronologyTag,
  CommodityTariffCommodityTag, CommonLocationTag,
} from '@matter/main';

import { TemperatureSensorDevice } from '@matter/main/devices/temperature-sensor';
import { LightSensorDevice } from '@matter/main/devices/light-sensor';
import { OnOffPlugInUnitDevice } from '@matter/main/devices/on-off-plug-in-unit';
import { EnergyEvseDevice } from '@matter/main/devices/energy-evse';
import { ThermostatDevice, ThermostatRequirements } from '@matter/main/devices/thermostat';
import { HeatPumpDevice } from '@matter/main/devices/heat-pump';
import { DishwasherDevice } from '@matter/main/devices/dishwasher';
import { LaundryWasherDevice } from '@matter/main/devices/laundry-washer';
import { ElectricalMeterDevice } from '@matter/main/devices/electrical-meter';
import { ElectricalEnergyTariffDevice } from '@matter/main/devices/electrical-energy-tariff';

import { EnergyEvseServer } from '@matter/main/behaviors/energy-evse';
import { ElectricalPowerMeasurementServer } from '@matter/main/behaviors/electrical-power-measurement';
import { ElectricalEnergyMeasurementServer } from '@matter/main/behaviors/electrical-energy-measurement';
import { PowerTopologyServer } from '@matter/main/behaviors/power-topology';
import { CommodityPriceServer } from '@matter/main/behaviors/commodity-price';
import { PowerSourceServer } from '@matter/main/behaviors/power-source';
import { DeviceEnergyManagementServer } from '@matter/main/behaviors/device-energy-management';
import { DescriptorServer } from '@matter/main/behaviors/descriptor';
import { UserLabelServer } from '@matter/main/behaviors/user-label';

import { ElectricalPowerMeasurement } from '@matter/main/clusters/electrical-power-measurement';
import { ElectricalEnergyMeasurement } from '@matter/main/clusters/electrical-energy-measurement';
import { PowerTopology } from '@matter/main/clusters/power-topology';
import { Thermostat } from '@matter/main/clusters/thermostat';
import { EnergyEvse } from '@matter/main/clusters/energy-evse';
import { CommodityPrice } from '@matter/main/clusters/commodity-price';
import { PowerSource } from '@matter/main/clusters/power-source';
import { DeviceEnergyManagement } from '@matter/main/clusters/device-energy-management';
import { Descriptor } from '@matter/main/clusters/descriptor';
import { Status, StatusResponseError, TariffUnit } from '@matter/main/types';

const VENDOR_ID = 0xfff1;
const PRODUCT_ID = 0x8000;

// ---- shared helpers --------------------------------------------------------

const MeasurementType = ElectricalEnergyMeasurement.MeasurementType;

function accuracyStruct(type, max = 1_000_000_000) {
  return {
    measurementType: type,
    measured: true,
    minMeasuredValue: 0,
    maxMeasuredValue: max,
    accuracyRanges: [{ rangeMin: 0, rangeMax: max, fixedMax: 1 }],
  };
}

// Behaviors + initial state that turn a device into one that reports AC power
// and cumulative imported energy. Shared by smart plug, EVSE and heat pump.
// Since matter.js 0.18 the default *Server exports select no features, so each
// one names the features it implements.
const meteringServers = [
  ElectricalPowerMeasurementServer.with(ElectricalPowerMeasurement.Feature.AlternatingCurrent),
  ElectricalEnergyMeasurementServer.with(
    ElectricalEnergyMeasurement.Feature.ImportedEnergy,
    ElectricalEnergyMeasurement.Feature.CumulativeEnergy,
  ),
  PowerTopologyServer.with(PowerTopology.Feature.NodeTopology),
];

function meteringInitialState() {
  return {
    electricalPowerMeasurement: {
      powerMode: ElectricalPowerMeasurement.PowerMode.Ac,
      numberOfMeasurementTypes: 1,
      accuracy: [accuracyStruct(MeasurementType.ActivePower)],
      activePower: 0,
      rmsVoltage: 230_000,
      rmsCurrent: 0,
      voltage: 230_000,
      activeCurrent: 0,
    },
    electricalEnergyMeasurement: {
      // cumulativeEnergyImported/Exported are conformance-managed and may NOT be
      // set as plain attributes — they are written at runtime via setMeasurement().
      accuracy: accuracyStruct(MeasurementType.ElectricalEnergy),
    },
  };
}

const MATTER_EPOCH_UNIX_S = 946_684_800;

// matter.js ships EnergyEvseServer without command handlers (the device decides
// what a command means). This one records the controller's request in the
// cluster state; Go sees those writes as fabric-originated attribute changes
// and lets the simulated charger follow them, like a real EVSE that accepts an
// EMS command and then acts on it.
// Command handlers report what a controller asked for to Go through the node's
// emit function, for requests that are not a single attribute (a power with a
// duration, a schedule of charging targets).
const emitters = new WeakMap(); // main Endpoint -> (cluster, attribute, value) => void

function report(endpoint, cluster, attribute, value) {
  emitters.get(endpoint)?.(cluster, attribute, value);
}

class SimEnergyEvseServer extends EnergyEvseServer.with(EnergyEvse.Feature.ChargingPreferences) {
  // ChargingPreferences: a controller (or the owner through one) stores a
  // departure time and a target SoC or energy per weekday; the EVSE keeps them.
  // The schedules live in memory for the simulator's run.
  setTargets({ chargingTargetSchedules }) {
    const stored = new Map((targetsByEndpoint.get(this.endpoint) ?? []).map((s) => [s.dayOfWeekForSequence, s]));
    for (const sched of chargingTargetSchedules ?? []) {
      if ((sched.chargingTargets ?? []).length > 10) {
        throw new StatusResponseError('at most 10 charging targets per day', Status.ConstraintError);
      }
      stored.set(sched.dayOfWeekForSequence, sched);
    }
    const list = [...stored.values()].filter((s) => (s.chargingTargets ?? []).length > 0);
    targetsByEndpoint.set(this.endpoint, list);
    report(this.endpoint, 'energyEvse', 'chargingTargets', JSON.stringify(list, bigintToNumber));
  }

  getTargets() {
    return { chargingTargetSchedules: targetsByEndpoint.get(this.endpoint) ?? [] };
  }

  clearTargets() {
    targetsByEndpoint.set(this.endpoint, []);
    report(this.endpoint, 'energyEvse', 'chargingTargets', '[]');
  }

  enableCharging({ chargingEnabledUntil, minimumChargeCurrent, maximumChargeCurrent }) {
    const min = Number(minimumChargeCurrent);
    const max = Number(maximumChargeCurrent);
    if (min > max) {
      throw new StatusResponseError('minimumChargeCurrent exceeds maximumChargeCurrent', Status.ConstraintError);
    }
    this.state.minimumChargeCurrent = min;
    this.state.maximumChargeCurrent = max;
    this.state.chargingEnabledUntil = chargingEnabledUntil;
    this.state.supplyState = EnergyEvse.SupplyState.ChargingEnabled;
  }

  disable() {
    // The spec sets ChargingEnabledUntil to 0, the Matter epoch (2000-01-01). The
    // matter.js API speaks Unix seconds and converts, so 0 there is out of range.
    this.state.chargingEnabledUntil = MATTER_EPOCH_UNIX_S;
    this.state.supplyState = EnergyEvse.SupplyState.Disabled;
  }
}

const targetsByEndpoint = new WeakMap();

function bigintToNumber(_key, value) {
  return typeof value === 'bigint' ? Number(value) : value;
}

// Device Energy Management is a utility device type: matter.js adds it to the
// descriptor only for the behaviors that ask, so each DEM server declares it.
async function declareDem(agent) {
  (await agent.load(DescriptorServer)).addDeviceTypes('DeviceEnergyManagement');
}

// The EVSE device type requires DEM with PowerForecastReporting. The simulated
// charger publishes no forecast yet (Forecast is null), which the spec allows.
class SimEvseEnergyManagementServer extends DeviceEnergyManagementServer.with(
  DeviceEnergyManagement.Feature.PowerForecastReporting,
) {
  async initialize() {
    await declareDem(this.agent);
  }
}

// The heat pump device type requires DEM with PowerAdjustment: an energy
// manager asks the heat pump to run at most at a power for a duration, and the
// heat pump decides how. Go caps the compressor's electrical power while the
// adjustment lasts; the end comes from expiry or CancelPowerAdjustRequest.
const adjustTimers = new WeakMap(); // main Endpoint -> timeout

class SimHeatPumpEnergyManagementServer extends DeviceEnergyManagementServer.with(
  DeviceEnergyManagement.Feature.PowerAdjustment,
) {
  async initialize() {
    await declareDem(this.agent);
  }

  powerAdjustRequest({ power, duration, cause }) {
    if (this.state.optOutState !== DeviceEnergyManagement.OptOutState.NoOptOut) {
      throw new StatusResponseError('the owner opted this device out of optimisation', Status.ConstraintError);
    }
    const range = this.state.powerAdjustmentCapability?.powerAdjustCapability?.[0];
    const watts = Number(power);
    const seconds = Number(duration);
    if (range && (watts < Number(range.minPower) || watts > Number(range.maxPower)
        || seconds < range.minDuration || seconds > range.maxDuration)) {
      throw new StatusResponseError('power or duration outside PowerAdjustCapability', Status.ConstraintError);
    }
    clearTimeout(adjustTimers.get(this.endpoint));
    this.state.esaState = DeviceEnergyManagement.EsaState.PowerAdjustActive;
    this.state.powerAdjustmentCapability = {
      ...this.state.powerAdjustmentCapability,
      cause: cause === DeviceEnergyManagement.AdjustmentCause.GridOptimization
        ? DeviceEnergyManagement.PowerAdjustReason.GridOptimizationAdjustment
        : DeviceEnergyManagement.PowerAdjustReason.LocalOptimizationAdjustment,
    };
    const endpoint = this.endpoint;
    adjustStarts.set(endpoint, { at: Date.now(), energy: importedEnergy(endpoint) });
    report(endpoint, 'deviceEnergyManagement', 'adjustPowerMw', watts);
    report(endpoint, 'deviceEnergyManagement', 'adjustUntilUnix', Math.floor(Date.now() / 1000) + seconds);
    this.events.powerAdjustStart.emit(undefined, this.context); // the event has no fields
    adjustTimers.set(endpoint, setTimeout(() => {
      endpoint.act((agent) => agent.deviceEnergyManagement.endAdjustment(DeviceEnergyManagement.Cause.NormalCompletion))
        .catch((e) => process.stderr.write(`[matter-bridge] power adjustment end failed: ${e}\n`));
    }, seconds * 1000));
  }

  cancelPowerAdjustRequest() {
    if (this.state.esaState !== DeviceEnergyManagement.EsaState.PowerAdjustActive) {
      throw new StatusResponseError('no power adjustment is active', Status.InvalidInState);
    }
    this.endAdjustment(DeviceEnergyManagement.Cause.Cancelled);
  }

  endAdjustment(cause) {
    if (this.state.esaState !== DeviceEnergyManagement.EsaState.PowerAdjustActive) return;
    clearTimeout(adjustTimers.get(this.endpoint));
    const start = adjustStarts.get(this.endpoint) ?? { at: Date.now(), energy: 0 };
    this.state.esaState = DeviceEnergyManagement.EsaState.Online;
    this.state.powerAdjustmentCapability = {
      ...this.state.powerAdjustmentCapability,
      cause: DeviceEnergyManagement.PowerAdjustReason.NoAdjustment,
    };
    report(this.endpoint, 'deviceEnergyManagement', 'adjustUntilUnix', 0);
    this.events.powerAdjustEnd.emit({
      cause,
      duration: Math.round((Date.now() - start.at) / 1000),
      energyUse: Math.max(0, importedEnergy(this.endpoint) - start.energy),
    }, this.context);
  }
}

const adjustStarts = new WeakMap();

function importedEnergy(endpoint) {
  try {
    return Number(endpoint.state.electricalEnergyMeasurement.cumulativeEnergyImported?.energy ?? 0);
  } catch {
    return 0;
  }
}

// A mains-powered appliance's Power Source: wired AC, always active.
const WiredPowerSourceServer = PowerSourceServer.with(PowerSource.Feature.Wired);

function wiredPowerSourceState(description) {
  return {
    status: PowerSource.PowerSourceStatus.Active,
    order: 0,
    description,
    wiredCurrentType: PowerSource.WiredCurrentType.Ac,
  };
}

function demState(esaType, absMaxPowerMw, extra = {}) {
  return {
    esaType,
    esaCanGenerate: false,
    esaState: DeviceEnergyManagement.EsaState.Online,
    absMinPower: 0,
    absMaxPower: absMaxPowerMw,
    ...extra,
  };
}

// The price feed publishes a tariff: the current price and a forecast that Go
// computes. matter.js leaves the cluster's optional GetDetailedPriceRequest
// unimplemented; it answers from the same state. GetDetailedForecastRequest is
// a large-message command that needs TCP, which these nodes do not offer;
// consumers read the forecast through the PriceForecast attribute.
class SimCommodityPriceServer extends CommodityPriceServer.with(CommodityPrice.Feature.Forecasting) {
  getDetailedPriceRequest() {
    return { currentPrice: this.state.currentPrice };
  }
}

// ISO 4217 numeric code; prices are in öre (decimalPoints 2) per kWh.
const CURRENCY_SEK = { currency: 752, decimalPoints: 2 };

function modeOption(label, mode, tag) {
  return { label, mode, modeTags: tag === undefined ? [] : [{ value: tag }] };
}

// ---- per-device-type builders ---------------------------------------------
// Each builder returns { type: EndpointFactory, state: initialState }.

const builders = {
  tempsensor(defaults) {
    return {
      type: TemperatureSensorDevice,
      state: {
        temperatureMeasurement: {
          measuredValue: num(defaults.measuredValue, 2000),
          minMeasuredValue: -4000,
          maxMeasuredValue: 8000,
        },
      },
    };
  },

  lightsensor(defaults) {
    return {
      type: LightSensorDevice,
      state: {
        illuminanceMeasurement: {
          measuredValue: num(defaults.measuredValue, 1),
          minMeasuredValue: 1,
          maxMeasuredValue: 0xfffe,
        },
      },
    };
  },

  smartplug(defaults) {
    return {
      type: OnOffPlugInUnitDevice.with(...meteringServers),
      state: {
        onOff: { onOff: bool(defaults.onOff, false) },
        ...meteringInitialState(),
      },
    };
  },

  evse(defaults) {
    return {
      type: EnergyEvseDevice.with(SimEnergyEvseServer, ...meteringServers, WiredPowerSourceServer, SimEvseEnergyManagementServer),
      state: {
        powerSource: wiredPowerSourceState('Mains'),
        deviceEnergyManagement: demState(DeviceEnergyManagement.EsaType.Evse, 32 * 230 * 1000, { forecast: null }),
        energyEvse: {
          state: 0, // NotPluggedIn
          supplyState: EnergyEvse.SupplyState.ChargingEnabled,
          chargingEnabledUntil: null, // no expiry until a controller sets one
          faultState: 0, // NoError
          minimumChargeCurrent: num(defaults.minimumChargeCurrent, 6000),
          maximumChargeCurrent: num(defaults.maximumChargeCurrent, 32000),
        },
        energyEvseMode: {
          supportedModes: [modeOption('Manual', 1, 16384), modeOption('Auto', 2, 0)],
          currentMode: 1,
        },
        ...meteringInitialState(),
      },
    };
  },

  thermostat(defaults) {
    const ThermostatServer = ThermostatRequirements.ThermostatServer.with(
      Thermostat.Feature.Heating,
      Thermostat.Feature.Cooling,
      Thermostat.Feature.AutoMode,
    );
    return {
      type: ThermostatDevice.with(ThermostatServer),
      state: {
        thermostat: thermostatState(defaults),
      },
    };
  },

  heatpump(defaults) {
    // The Heat Pump device type (Device Library 14.5): Power Source, Electrical
    // Sensor and Device Energy Management (PowerAdjustment) on the heat pump's
    // endpoint, and the room thermostat as a composed Thermostat device type on
    // its own endpoint, with a tag list and a User Label.
    const ThermostatServer = ThermostatRequirements.ThermostatServer.with(
      Thermostat.Feature.Heating,
      Thermostat.Feature.Cooling,
      Thermostat.Feature.AutoMode,
    );
    const TaggedDescriptor = DescriptorServer.with(Descriptor.Feature.TagList);
    return {
      type: HeatPumpDevice.with(TaggedDescriptor, ...meteringServers, WiredPowerSourceServer, SimHeatPumpEnergyManagementServer),
      state: {
        descriptor: { tagList: [PowerSourceTag.Grid] },
        powerSource: wiredPowerSourceState('Mains'),
        deviceEnergyManagement: demState(DeviceEnergyManagement.EsaType.SpaceHeating, 3_000_000, {
          optOutState: DeviceEnergyManagement.OptOutState.NoOptOut,
          powerAdjustmentCapability: {
            powerAdjustCapability: [{ minPower: 0, maxPower: 3_000_000, minDuration: 60, maxDuration: 6 * 3600 }],
            cause: DeviceEnergyManagement.PowerAdjustReason.NoAdjustment,
          },
        }),
        ...meteringInitialState(),
      },
      parts: [{
        id: 'thermostat',
        type: ThermostatDevice.with(ThermostatServer, TaggedDescriptor, UserLabelServer),
        state: {
          descriptor: { tagList: [CommonLocationTag.Indoor] },
          userLabel: { labelList: [] },
          thermostat: thermostatState(defaults),
        },
      }],
    };
  },

  // A whole-site (estate) electricity meter at the grid connection. Go feeds it
  // the site's net power every tick; positive is import, negative export.
  sitemeter() {
    return {
      type: ElectricalMeterDevice.with(
        ElectricalPowerMeasurementServer.with(ElectricalPowerMeasurement.Feature.AlternatingCurrent),
        ElectricalEnergyMeasurementServer.with(
          ElectricalEnergyMeasurement.Feature.ImportedEnergy,
          ElectricalEnergyMeasurement.Feature.ExportedEnergy,
          ElectricalEnergyMeasurement.Feature.CumulativeEnergy,
        ),
        // The Electrical Meter must also be an Electrical Sensor (Device Library
        // 14.8); PowerTopology is that device type's cluster and declares it.
        PowerTopologyServer.with(PowerTopology.Feature.NodeTopology),
      ),
      state: {
        electricalPowerMeasurement: {
          powerMode: ElectricalPowerMeasurement.PowerMode.Ac,
          numberOfMeasurementTypes: 1,
          accuracy: [accuracyStruct(MeasurementType.ActivePower)],
          activePower: 0,
          rmsVoltage: 230_000,
          rmsCurrent: 0,
        },
        electricalEnergyMeasurement: {
          accuracy: accuracyStruct(MeasurementType.ElectricalEnergy),
        },
      },
    };
  },

  // Broadcasts the electricity price to the fabric (Matter 1.5 Electrical
  // Energy Tariff + CommodityPrice) for other devices to schedule around.
  pricefeed() {
    return {
      type: ElectricalEnergyTariffDevice.with(SimCommodityPriceServer),
      state: {
        // Matter 1.6.1 Device Library 14.7.6: the Commodity tag (ElectricalEnergy)
        // is mandatory, and Current marks the active tariff. The rest follow the
        // spec's basic topology: grid power, imported, AC.
        descriptor: {
          tagList: [
            CommodityTariffCommodityTag.ElectricalEnergy,
            PowerSourceTag.Grid,
            CommodityTariffFlowTag.Import,
            ElectricalMeasurementTag.Ac,
            CommodityTariffChronologyTag.Current,
          ],
        },
        commodityPrice: {
          tariffUnit: TariffUnit.KWh,
          currency: CURRENCY_SEK,
          currentPrice: null,
          priceForecast: [],
        },
      },
    };
  },

  dishwasher(defaults) {
    return {
      type: DishwasherDevice,
      state: {
        operationalState: operationalStateInitial(),
      },
    };
  },

  laundrywasher(defaults) {
    return {
      type: LaundryWasherDevice,
      state: {
        operationalState: operationalStateInitial(),
      },
    };
  },
};

function thermostatState(defaults) {
  return {
    localTemperature: num(defaults.localTemperature, 2100),
    occupiedHeatingSetpoint: num(defaults.occupiedHeatingSetpoint, 2100),
    occupiedCoolingSetpoint: num(defaults.occupiedCoolingSetpoint, 2600),
    systemMode: num(defaults.systemMode, 4), // Heat
    controlSequenceOfOperation: 4, // CoolingAndHeating
    minHeatSetpointLimit: 700,
    maxHeatSetpointLimit: 3000,
    minCoolSetpointLimit: 1600,
    maxCoolSetpointLimit: 3200,
  };
}

function operationalStateInitial() {
  return {
    phaseList: null,
    currentPhase: null,
    countdownTime: null,
    operationalStateList: [
      { operationalStateId: 0 }, // Stopped
      { operationalStateId: 1 }, // Running
      { operationalStateId: 2 }, // Paused
      { operationalStateId: 3 }, // Error
    ],
    operationalState: 0,
  };
}

// ---- generic build / attribute bridge --------------------------------------

export async function buildDevice(params, emit) {
  const builder = builders[params.type];
  if (!builder) throw new Error(`unknown device type: ${params.type}`);

  const defaults = params.defaults || {};
  const { type: endpointType, state, parts = [] } = builder(defaults);

  const environment = Environment.default;
  // Direct matter.js storage to the Go-provided root (fabrics persist there,
  // namespaced by node id). Must be set before the storage service is used.
  const storagePath = process.env.MATTER_STORAGE_PATH;
  if (storagePath) {
    environment.vars.set('storage.path', storagePath);
  }

  const node = await ServerNode.create(ServerNode.RootEndpoint, {
    environment,
    id: params.nodeId,
    network: { port: params.port },
    commissioning: { passcode: params.passcode, discriminator: params.discriminator },
    productDescription: { name: params.deviceName || params.type, deviceType: endpointType.deviceType },
    basicInformation: {
      vendorId: VendorId(params.vendorId || VENDOR_ID),
      vendorName: 'Device Simulator',
      productId: params.productId || PRODUCT_ID,
      productName: params.deviceName || params.type,
      nodeLabel: params.deviceName || params.type,
      serialNumber: params.serial,
    },
  });

  const endpoint = new Endpoint(endpointType, { id: 'main', ...state });
  await node.add(endpoint);
  // Composed device types (the heat pump's thermostat) live on child endpoints.
  const endpoints = [endpoint];
  for (const part of parts) {
    const child = new Endpoint(part.type, { id: part.id, ...part.state });
    await endpoint.add(child);
    endpoints.push(child);
  }
  emitters.set(endpoint, (cluster, attribute, value) =>
    emit({ event: 'attributeChanged', nodeId: params.nodeId, cluster, attribute, value, source: 'fabric' }));

  // Reflect controller-driven changes back to Go so simulated physics stay in
  // sync with external control (e.g. a Home app toggling the plug).
  for (const ep of endpoints) wireExternalChanges(ep, params.nodeId, emit);
  wireCommissioning(node, params.nodeId, emit);

  await node.start();

  const codes = node.state.commissioning.pairingCodes || {};
  return {
    node,
    endpoint,
    pairingCode: codes.manualPairingCode || '',
    qrCode: codes.qrPairingCode || '',
    commissioned: !!node.lifecycle.isCommissioned,
    fabricCount: fabricCount(node),
    applyChanges: (changes) => applyChanges(endpoints, changes),
    readState: () => Object.assign({}, ...endpoints.slice().reverse().map(readState)),
  };
}

function fabricCount(node) {
  try {
    return Object.keys(node.state.commissioning.fabrics || {}).length;
  } catch {
    return 0;
  }
}

// applyChanges pushes simulated values from Go into Matter attributes. Most are
// plain scalars; energy attributes wrap a number (mWh) into an EnergyMeasurement
// struct.
async function applyChanges(endpoints, changes) {
  // Each cluster is written on the endpoint that has it: the main endpoint
  // first, then composed child endpoints (the heat pump's thermostat).
  const home = (cluster) => endpoints.find((ep) => ep.state[cluster] !== undefined) ?? endpoints[0];
  const endpoint = endpoints[0];
  const patches = new Map(); // Endpoint -> { cluster: { attribute: value } }
  const energy = {}; // cumulative/periodic imported/exported in mWh

  for (const ch of changes) {
    if (ch.cluster === 'electricalEnergyMeasurement') {
      switch (ch.attribute) {
        case 'cumulativeEnergyImported': energy.cumImported = ch.value; continue;
        case 'cumulativeEnergyExported': energy.cumExported = ch.value; continue;
        case 'periodicEnergyImported': energy.perImported = ch.value; continue;
        case 'periodicEnergyExported': energy.perExported = ch.value; continue;
      }
    }
    const ep = home(ch.cluster);
    const patch = patches.get(ep) ?? {};
    patch[ch.cluster] = patch[ch.cluster] || {};
    patch[ch.cluster][ch.attribute] = ch.value;
    patches.set(ep, patch);
  }

  for (const [ep, patch] of patches) {
    await ep.set(patch);
  }

  // Energy attributes are conformance-managed: set them via the cluster's atomic
  // setMeasurement() (also emits the imported/exported energy events).
  const measurement = buildEnergyMeasurement(energy);
  if (measurement) {
    await endpoint.act((agent) => agent.electricalEnergyMeasurement.setMeasurement(measurement));
  }
}

function buildEnergyMeasurement(e) {
  const m = {};
  if (e.cumImported !== undefined || e.cumExported !== undefined) {
    m.cumulativeEnergy = {};
    if (e.cumImported !== undefined) m.cumulativeEnergy.imported = { energy: e.cumImported };
    if (e.cumExported !== undefined) m.cumulativeEnergy.exported = { energy: e.cumExported };
  }
  if (e.perImported !== undefined || e.perExported !== undefined) {
    m.periodicEnergy = {};
    if (e.perImported !== undefined) m.periodicEnergy.imported = { energy: e.perImported };
    if (e.perExported !== undefined) m.periodicEnergy.exported = { energy: e.perExported };
  }
  return Object.keys(m).length > 0 ? m : null;
}

function readState(endpoint) {
  const out = {};
  const st = endpoint.state;
  for (const clusterId of Object.keys(st)) {
    try {
      const cluster = st[clusterId];
      if (cluster && typeof cluster === 'object') {
        out[clusterId] = shallowPlain(cluster);
      }
    } catch {
      // skip clusters that throw on enumeration
    }
  }
  return out;
}

function shallowPlain(obj) {
  const out = {};
  for (const k of Object.keys(obj)) {
    const v = obj[k];
    const t = typeof v;
    if (v === null || t === 'number' || t === 'string' || t === 'boolean') {
      out[k] = v;
    } else if (t === 'bigint') {
      out[k] = Number(v);
    }
  }
  return out;
}

// Property names of obj including inherited ones. matter.js 0.18 defines the
// "<attribute>$Changed" observables on the events object's prototype, so
// Object.keys() alone finds none of them.
function allKeys(obj) {
  const keys = new Set();
  for (let o = obj; o && o !== Object.prototype; o = Object.getPrototypeOf(o)) {
    for (const k of Object.getOwnPropertyNames(o)) keys.add(k);
  }
  return keys;
}

function wireExternalChanges(endpoint, nodeId, emit) {
  const events = endpoint.events;
  if (!events) return;
  for (const clusterId of Object.keys(events)) {
    const cluster = events[clusterId];
    if (!cluster || typeof cluster !== 'object') continue;
    for (const key of allKeys(cluster)) {
      if (!key.endsWith('$Changed')) continue;
      const attr = key.slice(0, -'$Changed'.length);
      const observable = cluster[key];
      if (!observable || typeof observable.on !== 'function') continue;
      observable.on((value, oldValue, context) => {
        const external = !!(context && context.fabric !== undefined);
        if (!external) return; // ignore our own writes
        if (typeof value === 'bigint') value = Number(value); // e.g. currents in mA; JSON has no bigint
        if (value === null || ['number', 'string', 'boolean'].includes(typeof value)) {
          emit({ event: 'attributeChanged', nodeId, cluster: clusterId, attribute: attr, value, source: 'fabric' });
        }
      });
    }
  }
}

function wireCommissioning(node, nodeId, emit) {
  try {
    node.events.commissioning.commissioned.on(() => {
      emit({ event: 'commissioned', nodeId, fabricCount: fabricCount(node) });
    });
    node.events.commissioning.decommissioned.on(() => {
      emit({ event: 'decommissioned', nodeId, fabricCount: fabricCount(node) });
    });
    node.events.commissioning.fabricsChanged.on((fabricIndex, action) => {
      emit({ event: 'fabricsChanged', nodeId, fabricIndex, action, fabricCount: fabricCount(node) });
    });
  } catch (e) {
    process.stderr.write(`[matter-bridge] failed to wire commissioning events: ${e}\n`);
  }
}

// ---- small coercion helpers ------------------------------------------------

function num(v, fallback) {
  return typeof v === 'number' && !Number.isNaN(v) ? v : fallback;
}
function bool(v, fallback) {
  if (typeof v === 'boolean') return v;
  if (typeof v === 'number') return v !== 0;
  return fallback;
}
