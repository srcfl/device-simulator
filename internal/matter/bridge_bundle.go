//go:build matter_bundle

package matter

import _ "embed"

// Release builds embed the bridge's dependencies so the host needs only
// Node.js. CI generates bridge/node_modules.tgz from package-lock.json with
// `make vendor-matter` (npm ci) right before `go build -tags matter_bundle`;
// the archive is never committed.
//
//go:embed bridge/node_modules.tgz
var nodeModulesBundle []byte

func bundledNodeModules() ([]byte, bool) { return nodeModulesBundle, true }
