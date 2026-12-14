// Route ALL matter.js diagnostics to stderr.
//
// matter.js's default log destination writes to the JS console (stdout). The Go
// bridge uses stdout exclusively for the NDJSON control channel, so any matter.js
// log on stdout would corrupt it. Redirect to stderr (where Go captures it as
// device logs) and apply the configured level. Importing this module performs
// the side effect; import it FIRST, before anything creates a ServerNode.

import { Logger } from '@matter/main';

try {
  const dest = Logger.destinations && Logger.destinations.default;
  if (dest) {
    dest.write = (text) => {
      const line = typeof text === 'string' ? text : String(text);
      process.stderr.write(line.endsWith('\n') ? line : line + '\n');
    };
  }
  // Default to 'notice' so commissioning/fabric messages reach Go's logs without
  // the very chatty debug stream. Override with MATTER_LOG_LEVEL.
  Logger.level = process.env.MATTER_LOG_LEVEL || 'notice';
} catch (e) {
  process.stderr.write(`[matter-bridge] failed to configure matter.js logger: ${e}\n`);
}
