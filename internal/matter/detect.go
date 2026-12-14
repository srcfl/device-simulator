package matter

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

// nodeRequirement is the Node.js range matter.js 0.18 declares in its engines
// field (>=20.19.0 <21 || >=22.13.0). Keep it in step with bridge/package.json.
const nodeRequirement = "v20.19+ or v22.13+"

// nodeSupported reports whether a Node.js version is inside nodeRequirement.
func nodeSupported(major, minor int) bool {
	switch {
	case major == 20:
		return minor >= 19
	case major == 22:
		return minor >= 13
	default:
		return major > 22
	}
}

// NodeInfo describes the detected Node.js runtime.
type NodeInfo struct {
	Path      string
	Version   string // raw, e.g. "v22.23.1"
	Major     int
	Available bool
	Reason    string // human-readable explanation when Available is false
}

// Indirection points for testing without a real Node install.
var (
	lookPath   = exec.LookPath
	runVersion = func(path string) (string, error) {
		out, err := exec.Command(path, "--version").Output()
		return string(out), err
	}
)

var (
	detectOnce sync.Once
	detected   NodeInfo
)

// DetectNode resolves and caches the Node.js runtime once per process.
func DetectNode() NodeInfo {
	detectOnce.Do(func() { detected = detectNode() })
	return detected
}

// detectNode performs the (uncached) detection. Kept separate so tests can
// exercise it directly via the lookPath/runVersion indirection.
func detectNode() NodeInfo {
	path := os.Getenv("MATTER_NODE_PATH")
	if path == "" {
		var err error
		path, err = lookPath("node")
		if err != nil {
			return NodeInfo{
				Available: false,
				Reason:    "Node.js not found on PATH — install Node.js " + nodeRequirement + " to use Matter",
			}
		}
	}

	verStr, err := runVersion(path)
	if err != nil {
		return NodeInfo{
			Path:      path,
			Available: false,
			Reason:    "failed to run node --version: " + err.Error(),
		}
	}

	ver := strings.TrimSpace(verStr)
	major, minor := parseNodeVersion(ver)
	if !nodeSupported(major, minor) {
		return NodeInfo{
			Path:      path,
			Version:   ver,
			Major:     major,
			Available: false,
			Reason:    fmt.Sprintf("Node.js %s is not supported by matter.js — install %s to use Matter", ver, nodeRequirement),
		}
	}

	return NodeInfo{Path: path, Version: ver, Major: major, Available: true}
}

// parseNodeVersion extracts major and minor from strings like "v22.23.1" or
// "22.23.1". A part that cannot be parsed is 0.
func parseNodeVersion(ver string) (major, minor int) {
	parts := strings.SplitN(strings.TrimPrefix(strings.TrimSpace(ver), "v"), ".", 3)
	major, _ = strconv.Atoi(parts[0])
	if len(parts) > 1 {
		minor, _ = strconv.Atoi(parts[1])
	}
	return major, minor
}
