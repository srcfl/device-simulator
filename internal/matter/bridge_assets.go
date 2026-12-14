package matter

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// The Node bridge program (source, package.json and the package-lock.json that
// pins its dependencies) is embedded into the Go binary. The dependencies
// themselves come one of two ways:
//
//   - Release builds (-tags matter_bundle) also embed node_modules.tgz, which CI
//     builds from package-lock.json with `npm ci` (see bridge_bundle.go). The
//     host then needs only Node.js.
//   - Any other build installs the locked dependencies on first use with
//     `npm ci` into the cache directory, which needs npm and network once.
//
// Either way the dependency tree comes from package-lock.json; nothing built
// from it is committed.
//
//go:embed bridge/index.mjs bridge/package.json bridge/package-lock.json bridge/lib
var bridgeFS embed.FS

var (
	bridgeMu  sync.Mutex
	bridgeDir string
)

// ensureBridgeExtracted prepares the bridge in a per-user cache directory keyed
// by a content hash, so a new build re-extracts but repeated launches do not.
// A failure is not cached: an install that failed (for example offline) is
// retried on the next call. Returns the directory that contains index.mjs and
// node_modules.
func ensureBridgeExtracted() (string, error) {
	bridgeMu.Lock()
	defer bridgeMu.Unlock()
	if bridgeDir != "" {
		return bridgeDir, nil
	}
	dir, err := extractBridge()
	if err != nil {
		return "", err
	}
	bridgeDir = dir
	return dir, nil
}

func extractBridge() (string, error) {
	hash, err := bridgeContentHash()
	if err != nil {
		return "", err
	}

	root := bridgeCacheRoot()
	dir := filepath.Join(root, "bridge-"+hash)
	marker := filepath.Join(dir, ".extracted")

	if _, err := os.Stat(marker); err == nil {
		return dir, nil // already prepared for this build
	}

	// Fresh extraction: remove any partial dir, then write source + deps.
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}

	if err := writeEmbeddedSource(dir); err != nil {
		return "", fmt.Errorf("write bridge source: %w", err)
	}
	if bundle, ok := bundledNodeModules(); ok {
		if err := extractNodeModules(dir, bundle); err != nil {
			return "", fmt.Errorf("extract node_modules: %w", err)
		}
	} else if err := installNodeModules(dir); err != nil {
		return "", err
	}

	if err := os.WriteFile(marker, []byte(hash), 0o644); err != nil {
		return "", err
	}
	return dir, nil
}

// installNodeModules runs `npm ci` in dir against the embedded lockfile. It is
// the path for builds without the matter_bundle tag.
func installNodeModules(dir string) error {
	npm, err := findNPM()
	if err != nil {
		return fmt.Errorf("this build does not bundle matter.js and npm was not found to install it (%v); "+
			"use a release build, or install npm", err)
	}
	cmd := exec.Command(npm, "ci", "--omit=dev", "--no-audit", "--no-fund", "--loglevel=error")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("npm ci for the matter.js bridge failed: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// findNPM prefers the npm installed beside the detected node, then PATH.
// MATTER_NPM_PATH overrides both.
func findNPM() (string, error) {
	if p := os.Getenv("MATTER_NPM_PATH"); p != "" {
		return p, nil
	}
	names := []string{"npm"}
	if runtime.GOOS == "windows" {
		names = []string{"npm.cmd", "npm.exe"}
	}
	if node := DetectNode(); node.Path != "" {
		for _, n := range names {
			p := filepath.Join(filepath.Dir(node.Path), n)
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
	}
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p, nil
		}
	}
	return "", errors.New("npm not on PATH")
}

// writeEmbeddedSource copies index.mjs, package.json and lib/** out of the
// embedded FS, preserving the directory layout (minus the leading "bridge/").
func writeEmbeddedSource(dir string) error {
	return fs.WalkDir(bridgeFS, "bridge", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "bridge" {
			return nil
		}
		rel, _ := filepath.Rel("bridge", path)
		target := filepath.Join(dir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := bridgeFS.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

// extractNodeModules untars a node_modules.tgz into dir.
func extractNodeModules(dir string, archive []byte) error {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}

		target := filepath.Join(dir, filepath.Clean(hdr.Name))
		// Guard against path traversal in archive entries.
		if rel, err := filepath.Rel(dir, target); err != nil || rel == ".." || hasDotDotPrefix(rel) {
			return fmt.Errorf("invalid archive path: %s", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			out.Close()
		}
	}
	return nil
}

func hasDotDotPrefix(rel string) bool {
	return len(rel) >= 3 && rel[0] == '.' && rel[1] == '.' && (rel[2] == filepath.Separator || rel[2] == '/')
}

// bridgeContentHash covers every embedded bridge file, the lockfile and the
// bundle (or its absence), so any change to the bridge or its dependencies
// gets a fresh cache directory.
func bridgeContentHash() (string, error) {
	h := sha256.New()
	err := fs.WalkDir(bridgeFS, "bridge", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := bridgeFS.ReadFile(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s|%d|", path, len(data))
		h.Write(data)
		return nil
	})
	if err != nil {
		return "", err
	}
	if bundle, ok := bundledNodeModules(); ok {
		h.Write([]byte("bundle|"))
		h.Write(bundle)
	} else {
		h.Write([]byte("npm-ci|"))
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

func bridgeCacheRoot() string {
	if dir, err := os.UserCacheDir(); err == nil {
		return filepath.Join(dir, "device-simulator", "matter")
	}
	return filepath.Join(os.TempDir(), "device-simulator-matter-bridge")
}
