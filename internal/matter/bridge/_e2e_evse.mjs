// End-to-end check of the EVSE command path with a real matter.js controller:
// a controller ServerNode (the 0.18 ClientNode API) commissions the simulated
// EVSE over the local network, sends EnableCharging and Disable, and the bridge
// must report both to Go as fabric-sourced attribute changes. Not embedded
// (underscore prefix). Run with:
//   node _e2e_evse.mjs
process.env.MATTER_LOG_LEVEL = process.env.MATTER_LOG_LEVEL || 'fatal';
process.env.MATTER_STORAGE_PATH = './.e2e-storage';

const { rmSync } = await import('node:fs');
rmSync('./.e2e-storage', { recursive: true, force: true });

const { buildDevice } = await import('./lib/devices/index.mjs');
const { ServerNode } = await import('@matter/main');
const { ControllerBehavior } = await import('@matter/main/node');
const { FabricAuthority } = await import('@matter/main/protocol');
const { GeneralCommissioning } = await import('@matter/main/clusters/general-commissioning');
const { EnergyEvse } = await import('@matter/main/clusters/energy-evse');
const { EnergyEvseClient } = await import('@matter/main/behaviors/energy-evse');

const events = [];
const passcode = 20202021;
// An unusual discriminator so the controller cannot pick another device on the LAN.
const discriminator = 3001;

const device = await buildDevice(
  {
    nodeId: 'e2e-evse', type: 'evse', serial: 'E2E-EVSE', port: 5790,
    passcode, discriminator, deviceName: 'E2E EVSE', defaults: {},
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
const fabricEvent = (attribute, value) => () =>
  events.some((e) => e.event === 'attributeChanged' && e.cluster === 'energyEvse'
    && e.attribute === attribute && e.value === value && e.source === 'fabric');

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
  check('controller commissioned the simulated EVSE', !!peer.lifecycle.isCommissioned);
  check('bridge reported the commissioning', await until(() => events.some((e) => e.event === 'commissioned')));

  const evse = peer.endpoints.for(1).commandsOf(EnergyEvseClient);

  // The EVSE device type (Device Library 14.1) also requires Power Source,
  // Device Energy Management and Electrical Sensor on the endpoint.
  const declared = () => (peer.endpoints.for(1).stateOf('descriptor').deviceTypeList ?? []).map((d) => d.deviceType);
  check('EVSE declares EVSE, Power Source, DEM and Electrical Sensor',
    await until(() => [0x050c, 0x0011, 0x050d, 0x0510].every((t) => declared().includes(t))), declared().map((t) => '0x' + t.toString(16)).join(' '));

  // ChargingPreferences: a departure at 07:00 on Mondays with 80 % SoC.
  const schedule = { dayOfWeekForSequence: { monday: true }, chargingTargets: [{ targetTimeMinutesPastMidnight: 420, targetSoC: 80 }] };
  await evse.setTargets({ chargingTargetSchedules: [schedule] });
  const got = await evse.getTargets();
  check('SetTargets then GetTargets returns the schedule',
    got.chargingTargetSchedules?.[0]?.chargingTargets?.[0]?.targetTimeMinutesPastMidnight === 420);
  check('SetTargets reaches Go', await until(() => events.some((e) => e.cluster === 'energyEvse' && e.attribute === 'chargingTargets')));

  // A Matter EnableCharging for 10 A that expires in an hour. matter.js converts
  // epoch-s fields itself: the JS API takes and reports Unix seconds.
  const enabledUntil = Math.floor(Date.now() / 1000) + 3600;
  await evse.enableCharging({ chargingEnabledUntil: enabledUntil, minimumChargeCurrent: 6000, maximumChargeCurrent: 10_000 });
  check('EnableCharging -> maximumChargeCurrent 10000 mA reaches Go', await until(fabricEvent('maximumChargeCurrent', 10_000)));
  check('EnableCharging -> chargingEnabledUntil reaches Go', await until(fabricEvent('chargingEnabledUntil', enabledUntil)));
  check('EnableCharging -> supplyState ChargingEnabled',
    device.endpoint.state.energyEvse.supplyState === EnergyEvse.SupplyState.ChargingEnabled);

  await evse.disable();
  check('Disable -> supplyState Disabled reaches Go', await until(fabricEvent('supplyState', EnergyEvse.SupplyState.Disabled)));

  let rejected = false;
  try {
    await evse.enableCharging({ chargingEnabledUntil: null, minimumChargeCurrent: 16_000, maximumChargeCurrent: 6000 });
  } catch {
    rejected = true;
  }
  check('EnableCharging with min > max is rejected', rejected);
} catch (e) {
  check('end-to-end run', false, String((e && e.message) || e));
} finally {
  await controller.close().catch(() => {});
  await device.node.close().catch(() => {});
  rmSync('./.e2e-storage', { recursive: true, force: true });
}

process.exit(failed ? 1 : 0);
