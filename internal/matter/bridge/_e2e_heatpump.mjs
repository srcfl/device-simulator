// End-to-end check of the heat pump with a real matter.js controller: it must
// meet the Heat Pump device type (Power Source, Device Energy Management,
// Electrical Sensor, and the thermostat as a composed Thermostat endpoint), and
// a PowerAdjustRequest must reach Go and end on CancelPowerAdjustRequest. Not
// embedded (underscore prefix). Run with:
//   node _e2e_heatpump.mjs
process.env.MATTER_LOG_LEVEL = process.env.MATTER_LOG_LEVEL || 'fatal';
process.env.MATTER_STORAGE_PATH = './.e2e-heatpump-storage';

const { rmSync } = await import('node:fs');
rmSync('./.e2e-heatpump-storage', { recursive: true, force: true });

const { buildDevice } = await import('./lib/devices/index.mjs');
const { ServerNode } = await import('@matter/main');
const { ControllerBehavior } = await import('@matter/main/node');
const { FabricAuthority } = await import('@matter/main/protocol');
const { GeneralCommissioning } = await import('@matter/main/clusters/general-commissioning');
const { DeviceEnergyManagement } = await import('@matter/main/clusters/device-energy-management');
const { DeviceEnergyManagementClient } = await import('@matter/main/behaviors/device-energy-management');

const events = [];
const passcode = 20202021;
// An unusual discriminator so the controller cannot pick another device on the LAN.
const discriminator = 3004;

const device = await buildDevice(
  {
    nodeId: 'e2e-heatpump', type: 'heatpump', serial: 'E2E-HP', port: 5793,
    passcode, discriminator, deviceName: 'E2E Heat Pump', defaults: {},
  },
  (e) => events.push(e),
);

const controller = await ServerNode.create(ServerNode.RootEndpointWithoutGroupcast.with(ControllerBehavior), {
  id: 'e2e-controller',
  commissioning: { enabled: false },
  controller: { adminFabricLabel: 'Simulator e2e' },
  subscriptions: { persistenceEnabled: false },
});
const fabrics = await controller.env.load(FabricAuthority);
await fabrics.defaultFabric({ adminFabricLabel: 'Simulator e2e' });
await controller.start();

let failed = false;
function check(label, ok, detail = '') {
  console.log(`${ok ? 'OK  ' : 'FAIL'} ${label}${detail ? ` (${detail})` : ''}`);
  if (!ok) failed = true;
}
const until = (pred, ms = 5000) => new Promise((resolve) => {
  const t0 = Date.now();
  const tick = () => (pred() ? resolve(true) : Date.now() - t0 > ms ? resolve(false) : setTimeout(tick, 50));
  tick();
});
const demEvent = (attribute, pred) => () =>
  events.some((e) => e.event === 'attributeChanged' && e.cluster === 'deviceEnergyManagement'
    && e.attribute === attribute && pred(e.value));

try {
  const peer = await controller.peers.commission({
    passcode,
    discriminator,
    discoveryCapabilities: { onIpNetwork: true },
    autoSubscribe: true,
    regulatoryLocation: GeneralCommissioning.RegulatoryLocationType.IndoorOutdoor,
    regulatoryCountryCode: 'XX',
    onAttestationFailure: () => true, // test vendor 0xFFF1 has no production attestation
    timeout: 30_000,
  });
  check('controller commissioned the simulated heat pump', !!peer.lifecycle.isCommissioned);

  const declared = (n) => (peer.endpoints.for(n).stateOf('descriptor').deviceTypeList ?? []).map((d) => d.deviceType);
  check('heat pump declares Heat Pump, Power Source, DEM and Electrical Sensor',
    await until(() => [0x0309, 0x0011, 0x050d, 0x0510].every((t) => declared(1).includes(t))), declared(1).map((t) => '0x' + t.toString(16)).join(' '));
  check('the thermostat is a composed Thermostat on endpoint 2',
    await until(() => declared(2).includes(0x0301)));
  check('the thermostat endpoint reports the room temperature',
    await until(() => typeof peer.endpoints.for(2).stateOf('thermostat').localTemperature === 'number'));

  const dem = peer.endpoints.for(1).commandsOf(DeviceEnergyManagementClient);
  await dem.powerAdjustRequest({ power: 500_000, duration: 600, cause: DeviceEnergyManagement.AdjustmentCause.LocalOptimization });
  check('PowerAdjustRequest -> 500 W reaches Go', await until(demEvent('adjustPowerMw', (v) => v === 500_000)));
  check('PowerAdjustRequest -> its end time reaches Go', await until(demEvent('adjustUntilUnix', (v) => v > Date.now() / 1000)));
  // The controller learns state through its subscription, which reports within
  // the negotiated interval rather than at once.
  check('esaState is PowerAdjustActive',
    await until(() => peer.endpoints.for(1).stateOf('deviceEnergyManagement').esaState === DeviceEnergyManagement.EsaState.PowerAdjustActive, 70_000));

  let rejected = false;
  try {
    await dem.powerAdjustRequest({ power: 9_000_000, duration: 600, cause: DeviceEnergyManagement.AdjustmentCause.LocalOptimization });
  } catch {
    rejected = true;
  }
  check('a power above PowerAdjustCapability is rejected', rejected);

  await dem.cancelPowerAdjustRequest();
  check('CancelPowerAdjustRequest ends the adjustment in Go', await until(demEvent('adjustUntilUnix', (v) => v === 0)));
  check('esaState is Online again',
    await until(() => peer.endpoints.for(1).stateOf('deviceEnergyManagement').esaState === DeviceEnergyManagement.EsaState.Online, 70_000));
} catch (e) {
  check('end-to-end run', false, String((e && e.message) || e));
} finally {
  await controller.close().catch(() => {});
  await device.node.close().catch(() => {});
  rmSync('./.e2e-heatpump-storage', { recursive: true, force: true });
}

process.exit(failed ? 1 : 0);
