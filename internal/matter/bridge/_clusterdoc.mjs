// Prints, per simulated device type, which clusters and features the spec
// requires, which it allows, and which the simulator enables. Not embedded.
process.env.MATTER_LOG_LEVEL = 'fatal';
process.env.MATTER_STORAGE_PATH = './.clusterdoc-storage';
const { buildDevice } = await import('./lib/devices/index.mjs');
const { Matter } = await import('@matter/main/model');
const { rmSync } = await import('node:fs');
const types = ['tempsensor','lightsensor','smartplug','evse','thermostat','heatpump','dishwasher','laundrywasher','sitemeter','pricefeed'];
const conf = (x) => (x?.conformance?.toString?.() || '').trim() || 'M';
const out = {};
let port = 5800;
for (const type of types) {
  const dev = await buildDevice({ nodeId: `doc-${type}`, type, serial: `DOC-${type}`, port: port++, passcode: 20202021, discriminator: 3840, deviceName: type, defaults: {} }, () => {});
  const ep = dev.endpoint;
  const dtId = ep.type.deviceType;
  const dt = Matter.deviceTypes.find(d => d.id === dtId);
  const enabled = {};
  for (const [id, b] of Object.entries(ep.type.behaviors)) {
    const c = b.cluster; if (!c || !c.name) continue;
    const fm = ep.state[id]?.featureMap ?? {};
    enabled[c.name] = Object.entries(fm).filter(([, v]) => v).map(([k]) => k);
  }
  const composed = (dt?.requirements ?? dt?.children ?? []).filter(r => r.element !== 'serverCluster' && r.element !== 'clientCluster').map(r => `${r.element}:${r.name} ${conf(r)}`);
  const declared = ep.state.descriptor.deviceTypeList.map(d => '0x' + d.deviceType.toString(16).padStart(4, '0'));
  const childEndpoints = [...(ep.parts ?? [])].map(p => ({
    id: p.id,
    declared: p.state.descriptor.deviceTypeList.map(d => '0x' + d.deviceType.toString(16).padStart(4, '0')),
    clusters: Object.keys(p.state).filter(k => k !== 'descriptor'),
  }));
  for (const p of ep.parts ?? []) for (const [id, b] of Object.entries(p.type.behaviors)) {
    const c = b.cluster; if (!c || !c.name || enabled[c.name]) continue;
    enabled[c.name] = Object.entries(p.state[id]?.featureMap ?? {}).filter(([, v]) => v).map(([k]) => k);
  }
  const reqs = (dt?.requirements ?? dt?.children ?? []).filter(r => r.element === 'serverCluster');
  const rows = [];
  const seen = new Set();
  for (const r of reqs) {
    const cm = Matter.clusters.find(c => c.name === r.name);
    const dtFeat = r.children?.filter(x => x.element === 'feature').map(x => `${x.name} ${conf(x)}`) ?? [];
    const feats = (cm?.features?.children ?? cm?.featureMap?.children ?? []).map(f => `${f.title ?? f.name} (${conf(f)})`);
    rows.push({ cluster: r.name, deviceType: conf(r), dtFeat, specFeatures: feats, enabled: enabled[r.name] ?? null });
    seen.add(r.name);
  }
  for (const [name, f] of Object.entries(enabled)) if (!seen.has(name)) rows.push({ cluster: name, deviceType: 'not in device type', dtFeat: [], specFeatures: [], enabled: f });
  out[type] = { deviceType: `${dt?.name} (0x${dtId.toString(16).padStart(4,'0')})`, revision: dt?.revision ?? ep.type.deviceRevision, composed, declared, childEndpoints, rows };
  await dev.node.close();
}
try { rmSync('./.clusterdoc-storage', { recursive: true, force: true }); } catch {}
console.log(JSON.stringify(out, null, 1));
process.exit(0);
