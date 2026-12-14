// Registry of live matter.js ServerNodes keyed by nodeId.
//
// NOTE: this is the integration point with matter.js. The device-type factories
// in ./devices/*.mjs build the actual ServerNode + endpoints. This module owns
// the lifecycle (create/remove/shutdown) and the attribute read/write bridge.

import { buildDevice } from './devices/index.mjs';

/** @type {Map<string, { node: any, applyChanges: Function, readState: Function }>} */
const nodes = new Map();

export async function createDevice(params, emit) {
  if (nodes.has(params.nodeId)) {
    // Idempotent: a replay after a bridge restart re-creates with same config.
    await removeDevice({ nodeId: params.nodeId });
  }
  const device = await buildDevice(params, emit);
  nodes.set(params.nodeId, device);
  return {
    nodeId: params.nodeId,
    manualPairingCode: device.pairingCode,
    qrPairingCode: device.qrCode,
    port: params.port,
    commissioned: device.commissioned,
    fabricCount: device.fabricCount,
  };
}

export async function setAttributes(params) {
  const device = nodes.get(params.nodeId);
  if (!device) throw new Error(`unknown nodeId: ${params.nodeId}`);
  await device.applyChanges(params.changes || []);
  return { ok: true };
}

export async function getState(params) {
  const device = nodes.get(params.nodeId);
  if (!device) throw new Error(`unknown nodeId: ${params.nodeId}`);
  return await device.readState();
}

export async function removeDevice(params) {
  const device = nodes.get(params.nodeId);
  if (!device) return { ok: true };
  nodes.delete(params.nodeId);
  try {
    if (device.node && typeof device.node.close === 'function') {
      await device.node.close();
    }
  } catch {
    // best-effort teardown
  }
  return { ok: true };
}

export async function shutdownAll() {
  const ids = [...nodes.keys()];
  for (const id of ids) {
    await removeDevice({ nodeId: id });
  }
}
