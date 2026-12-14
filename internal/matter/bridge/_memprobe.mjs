// Measures the bridge's memory: Node alone, matter.js loaded, every device type
// running in one process (as the simulator runs them), and after a controller
// commissioned one of them. Not embedded (underscore prefix). Run with:
//   node _memprobe.mjs
process.env.MATTER_LOG_LEVEL = 'fatal';
process.env.MATTER_STORAGE_PATH = './.memprobe-storage';

const { rmSync } = await import('node:fs');
rmSync('./.memprobe-storage', { recursive: true, force: true });

const mb = (n) => (n / 1024 / 1024).toFixed(0);
const settle = () => new Promise((r) => setTimeout(r, 3000));
function report(label) {
  globalThis.gc?.();
  const m = process.memoryUsage();
  console.log(`${label.padEnd(34)} rss ${mb(m.rss).padStart(4)} MB  heap ${mb(m.heapUsed).padStart(4)} MB`);
}

report('node only');
const { buildDevice } = await import('./lib/devices/index.mjs');
await settle();
report('matter.js loaded');

const types = ['tempsensor', 'lightsensor', 'smartplug', 'evse', 'thermostat', 'heatpump', 'dishwasher', 'laundrywasher'];
const devices = [];
let port = 5800;
for (const type of types) {
  devices.push(await buildDevice({
    nodeId: `mem-${type}`, type, serial: `MEM-${type}`, port: port++,
    passcode: 20202021, discriminator: 3100 + devices.length, deviceName: type, defaults: {},
  }, () => {}));
}
await settle();
report(`${types.length} devices running`);

// One controller commissions the EVSE (an EMS joining the fabric).
const { ServerNode } = await import('@matter/main');
const { ControllerBehavior } = await import('@matter/main/node');
const { FabricAuthority } = await import('@matter/main/protocol');
const { GeneralCommissioning } = await import('@matter/main/clusters/general-commissioning');
const controller = await ServerNode.create(ServerNode.RootEndpointWithoutGroupcast.with(ControllerBehavior), {
  id: 'mem-controller', commissioning: { enabled: false },
  controller: { adminFabricLabel: 'memprobe' }, subscriptions: { persistenceEnabled: false },
});
await (await controller.env.load(FabricAuthority)).defaultFabric({ adminFabricLabel: 'memprobe' });
await controller.start();
await controller.peers.commission({
  passcode: 20202021, discriminator: 3103, discoveryCapabilities: { onIpNetwork: true },
  autoSubscribe: true, regulatoryLocation: GeneralCommissioning.RegulatoryLocationType.IndoorOutdoor,
  regulatoryCountryCode: 'XX', onAttestationFailure: () => true, timeout: 30_000,
});
await settle();
report('+ controller, 1 peer subscribed');

let peak = 0;
for (let i = 0; i < 20; i++) {
  await new Promise((r) => setTimeout(r, 500));
  peak = Math.max(peak, process.memoryUsage().rss);
}
console.log(`${'peak over the next 10 s'.padEnd(34)} rss ${mb(peak).padStart(4)} MB`);

await controller.close().catch(() => {});
for (const d of devices) await d.node.close().catch(() => {});
rmSync('./.memprobe-storage', { recursive: true, force: true });
process.exit(0);
