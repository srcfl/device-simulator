//go:build !matter_bundle

package matter

// Without the matter_bundle tag the binary carries no dependencies; the bridge
// installs them from the embedded package-lock.json with `npm ci` on first use.
func bundledNodeModules() ([]byte, bool) { return nil, false }
