// Registry of live matter.js ServerNodes keyed by nodeId.
//
// NOTE: this is the integration point with matter.js. The device-type factories
// in ./devices/*.mjs build the actual ServerNode + endpoints. This module owns
// the lifecycle (create/remove/shutdown) and the attribute read/write bridge.

import { QrCode } from '@matter/types';
import { buildDevice } from './devices/index.mjs';

// qrModules turns a Matter "MT:..." payload into the 21 rows of its QR code
// (Version 1), '1' for a dark module, so the web UI can draw a scannable code.
// matter.js draws the code with half-block characters, light modules in the
// foreground, inside a one-module light border: each character holds two rows.
export function qrModules(payload) {
  if (!payload) return [];
  const pixels = []; // pixel rows, true = light
  for (const line of QrCode.get(payload).split('\n').filter((l) => l.length > 0)) {
    const top = [];
    const bottom = [];
    for (const ch of line) {
      top.push(ch === '█' || ch === '▀'); // full block, upper half
      bottom.push(ch === '█' || ch === '▄'); // full block, lower half
    }
    pixels.push(top, bottom);
  }
  // Pixel row 0 is outside the border and row 1 is the border; columns 0 and 22
  // are the border.
  const rows = [];
  for (let y = 0; y < 21; y++) {
    rows.push(pixels[y + 2].slice(1, 22).map((light) => (light ? '0' : '1')).join(''));
  }
  return rows;
}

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
    qrModules: qrModules(device.qrCode),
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
