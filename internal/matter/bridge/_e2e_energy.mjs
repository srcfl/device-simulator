// End-to-end check of the site meter and the price feed with a real matter.js
// controller: it commissions both over the local network, subscribes, and must
// see what Go publishes (the site's power and energy; the current price and
// the forecast), the way any other device in the fabric would. It also calls
// GetDetailedPriceRequest. Not embedded (underscore prefix). Run with:
//   node _e2e_energy.mjs
process.env.MATTER_LOG_LEVEL = process.env.MATTER_LOG_LEVEL || 'fatal';
process.env.MATTER_STORAGE_PATH = './.e2e-energy-storage';

const { rmSync } = await import('node:fs');
rmSync('./.e2e-energy-storage', { recursive: true, force: true });

const { buildDevice } = await import('./lib/devices/index.mjs');
const { ServerNode } = await import('@matter/main');
const { ControllerBehavior } = await import('@matter/main/node');
const { FabricAuthority } = await import('@matter/main/protocol');
const { GeneralCommissioning } = await import('@matter/main/clusters/general-commissioning');
const { CommodityPriceClient } = await import('@matter/main/behaviors/commodity-price');

const passcode = 20202021;
const events = [];
// Unusual discriminators so the controller cannot pick another device on the LAN.
const meter = await buildDevice(
  { nodeId: 'e2e-meter', type: 'sitemeter', serial: 'E2E-EM', port: 5791, passcode, discriminator: 3002, deviceName: 'E2E Site Meter', defaults: {} },
  (e) => events.push(e),
);
const feed = await buildDevice(
  { nodeId: 'e2e-price', type: 'pricefeed', serial: 'E2E-PF', port: 5792, passcode, discriminator: 3003, deviceName: 'E2E Price Feed', defaults: {} },
  (e) => events.push(e),
);

const controller = await ServerNode.create(ServerNode.RootEndpointWithoutGroupcast.with(ControllerBehavior), {
  id: 'e2e-energy-controller',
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
const until = (pred, ms = 8000) => new Promise((resolve) => {
  const t0 = Date.now();
  const tick = () => {
    let ok = false;
    try { ok = pred(); } catch { ok = false; }
    if (ok) resolve(true);
    else if (Date.now() - t0 > ms) resolve(false);
    else setTimeout(tick, 100);
  };
  tick();
});
const commission = (discriminator) => controller.peers.commission({
  passcode,
  discriminator,
  discoveryCapabilities: { onIpNetwork: true },
  autoSubscribe: true,
  regulatoryLocation: GeneralCommissioning.RegulatoryLocationType.IndoorOutdoor,
  regulatoryCountryCode: 'XX',
  onAttestationFailure: () => true, // test vendor 0xFFF1 has no production attestation
  timeout: 30_000,
});

try {
  // --- site meter: Go's payload for a site importing 2.5 kW with 1.2 kWh in, 0.3 kWh out
  const meterPeer = await commission(3002);
  check('controller commissioned the site meter', !!meterPeer.lifecycle.isCommissioned);
  await meter.applyChanges([
    { cluster: 'electricalPowerMeasurement', attribute: 'activePower', value: 2_500_000 },
    { cluster: 'electricalPowerMeasurement', attribute: 'rmsCurrent', value: 10_870 },
    { cluster: 'electricalEnergyMeasurement', attribute: 'cumulativeEnergyImported', value: 1_200_000 },
    { cluster: 'electricalEnergyMeasurement', attribute: 'cumulativeEnergyExported', value: 300_000 },
  ]);
  const m = meterPeer.endpoints.for(1);
  check('controller reads the site power (2.5 kW import)',
    await until(() => Number(m.stateOf('electricalPowerMeasurement').activePower) === 2_500_000));
  check('controller reads imported energy',
    await until(() => Number(m.stateOf('electricalEnergyMeasurement').cumulativeEnergyImported?.energy) === 1_200_000));
  check('controller reads exported energy',
    await until(() => Number(m.stateOf('electricalEnergyMeasurement').cumulativeEnergyExported?.energy) === 300_000));
  await meter.applyChanges([{ cluster: 'electricalPowerMeasurement', attribute: 'activePower', value: -1_800_000 }]);
  check('an export reaches the controller as negative power',
    await until(() => Number(m.stateOf('electricalPowerMeasurement').activePower) === -1_800_000));

  // --- price feed: Go's payload for the current quarter-hour plus 56 quarter-hours
  // (14 h, the spec's maximum) of forecast, in öre/kWh
  const feedPeer = await commission(3003);
  check('controller commissioned the price feed', !!feedPeer.lifecycle.isCommissioned);
  const quarter = Math.floor(Date.now() / 900_000) * 900;
  const period = (i, price) => ({ periodStart: quarter + i * 900, periodEnd: quarter + (i + 1) * 900 - 1, price });
  const forecast = Array.from({ length: 56 }, (_, i) => period(i + 1, 50 + i * 2));
  await feed.applyChanges([
    { cluster: 'commodityPrice', attribute: 'currentPrice', value: period(0, 142) },
    { cluster: 'commodityPrice', attribute: 'priceForecast', value: forecast },
  ]);
  const p = feedPeer.endpoints.for(1);
  check('controller reads the current price (1.42 SEK/kWh)',
    await until(() => Number(p.stateOf('commodityPrice').currentPrice?.price) === 142));
  check('the current period is this quarter-hour, in Unix seconds',
    await until(() => p.stateOf('commodityPrice').currentPrice?.periodStart === quarter
      && p.stateOf('commodityPrice').currentPrice?.periodEnd === quarter + 899));
  check('controller reads a 14-hour forecast of 56 quarter-hours',
    await until(() => p.stateOf('commodityPrice').priceForecast?.length === 56));
  const st = p.stateOf('commodityPrice');
  check('currency is SEK with 2 decimals', st.currency?.currency === 752 && st.currency?.decimalPoints === 2);

  const commands = p.commandsOf(CommodityPriceClient);
  const now = await commands.getDetailedPriceRequest({ details: {} });
  check('GetDetailedPriceRequest answers with the current price', Number(now?.currentPrice?.price) === 142);
} catch (e) {
  check('end-to-end run', false, String((e && e.stack) || e));
} finally {
  await controller.close().catch(() => {});
  await meter.node.close().catch(() => {});
  await feed.node.close().catch(() => {});
  rmSync('./.e2e-energy-storage', { recursive: true, force: true });
}

process.exit(failed ? 1 : 0);
