// Device-type factories. buildDevice() constructs a matter.js ServerNode for
// the requested device type and returns a uniform handle that the registry
// drives. The Go side owns all physics; here we only expose the right Matter
// clusters and translate attribute writes/reads.
//
// Verified against @matter/main@0.16.11 — see ../../API_REFERENCE.md.

import '../log.mjs'; // pins matter.js logging to stderr (keeps stdout NDJSON-clean)
import { ServerNode, Endpoint, Environment, VendorId } from '@matter/main';

import { TemperatureSensorDevice } from '@matter/main/devices/temperature-sensor';
import { LightSensorDevice } from '@matter/main/devices/light-sensor';
import { OnOffPlugInUnitDevice } from '@matter/main/devices/on-off-plug-in-unit';
import { EnergyEvseDevice } from '@matter/main/devices/energy-evse';
import { ThermostatDevice, ThermostatRequirements } from '@matter/main/devices/thermostat';
import { HeatPumpDevice } from '@matter/main/devices/heat-pump';
import { DishwasherDevice } from '@matter/main/devices/dishwasher';
import { LaundryWasherDevice } from '@matter/main/devices/laundry-washer';

import { ElectricalPowerMeasurementServer } from '@matter/main/behaviors/electrical-power-measurement';
import { ElectricalEnergyMeasurementServer } from '@matter/main/behaviors/electrical-energy-measurement';
import { PowerTopologyServer } from '@matter/main/behaviors/power-topology';

import { ElectricalPowerMeasurement } from '@matter/main/clusters/electrical-power-measurement';
import { ElectricalEnergyMeasurement } from '@matter/main/clusters/electrical-energy-measurement';
import { PowerTopology } from '@matter/main/clusters/power-topology';
import { Thermostat } from '@matter/main/clusters/thermostat';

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
const meteringServers = [
  ElectricalPowerMeasurementServer.with(ElectricalPowerMeasurement.Feature.AlternatingCurrent),
  ElectricalEnergyMeasurementServer,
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
      type: EnergyEvseDevice.with(...meteringServers),
      state: {
        energyEvse: {
          state: 0, // NotPluggedIn
          supplyState: 1, // ChargingEnabled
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
    }
  }
  return out;
}

function wireExternalChanges(endpoint, nodeId, emit) {
  const events = endpoint.events;
  if (!events) return;
  for (const clusterId of Object.keys(events)) {
    const cluster = events[clusterId];
    if (!cluster || typeof cluster !== 'object') continue;
    for (const key of Object.keys(cluster)) {
      if (!key.endsWith('$Changed')) continue;
      const attr = key.slice(0, -'$Changed'.length);
      const observable = cluster[key];
      if (!observable || typeof observable.on !== 'function') continue;
      observable.on((value, oldValue, context) => {
        const external = !!(context && context.fabric !== undefined);
        if (!external) return; // ignore our own writes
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
