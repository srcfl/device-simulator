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
  CommodityTariffCommodityTag,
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

import { ElectricalPowerMeasurement } from '@matter/main/clusters/electrical-power-measurement';
import { ElectricalEnergyMeasurement } from '@matter/main/clusters/electrical-energy-measurement';
import { PowerTopology } from '@matter/main/clusters/power-topology';
import { Thermostat } from '@matter/main/clusters/thermostat';
import { EnergyEvse } from '@matter/main/clusters/energy-evse';
import { CommodityPrice } from '@matter/main/clusters/commodity-price';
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
class SimEnergyEvseServer extends EnergyEvseServer {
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
      type: EnergyEvseDevice.with(SimEnergyEvseServer, ...meteringServers),
      state: {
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
    // Heat pump = a thermostat that also reports electrical power/energy.
    const ThermostatServer = ThermostatRequirements.ThermostatServer.with(
      Thermostat.Feature.Heating,
      Thermostat.Feature.Cooling,
      Thermostat.Feature.AutoMode,
    );
    return {
      type: HeatPumpDevice.with(ThermostatServer, ...meteringServers),
      state: {
        thermostat: thermostatState(defaults),
        ...meteringInitialState(),
      },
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
  const { type: endpointType, state } = builder(defaults);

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

  // Reflect controller-driven changes back to Go so simulated physics stay in
  // sync with external control (e.g. a Home app toggling the plug).
  wireExternalChanges(endpoint, params.nodeId, emit);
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
    applyChanges: (changes) => applyChanges(endpoint, changes),
    readState: () => readState(endpoint),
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
async function applyChanges(endpoint, changes) {
  const patch = {};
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
    patch[ch.cluster] = patch[ch.cluster] || {};
    patch[ch.cluster][ch.attribute] = ch.value;
  }

  if (Object.keys(patch).length > 0) {
    await endpoint.set(patch);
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
