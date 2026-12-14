package matter

import (
	"errors"
	"testing"
)

func TestParseNodeVersion(t *testing.T) {
	cases := map[string][2]int{
		"v22.23.1": {22, 23},
		"22.23.1":  {22, 23},
		"v18.0.0":  {18, 0},
		" v20.5.0": {20, 5},
		"v24":      {24, 0},
		"garbage":  {0, 0},
		"":         {0, 0},
	}
	for in, want := range cases {
		if major, minor := parseNodeVersion(in); major != want[0] || minor != want[1] {
			t.Errorf("parseNodeVersion(%q) = %d.%d, want %d.%d", in, major, minor, want[0], want[1])
		}
	}
}

// matter.js 0.18 declares engines ">=20.19.0 <21.0.0 || >=22.13.0".
func TestNodeSupportedMatchesMatterJSEngines(t *testing.T) {
	cases := map[string]bool{
		"v18.20.0": false, "v20.18.3": false, "v20.19.0": true, "v20.20.1": true,
		"v21.7.3": false, "v22.12.0": false, "v22.13.0": true, "v24.1.0": true, "v26.12.1": true,
	}
	for ver, want := range cases {
		if got := nodeSupported(parseNodeVersion(ver)); got != want {
			t.Errorf("nodeSupported(%s) = %v, want %v", ver, got, want)
		}
	}
}

func TestDetectNode(t *testing.T) {
	origLook, origRun := lookPath, runVersion
	defer func() { lookPath, runVersion = origLook, origRun }()

	t.Run("not found", func(t *testing.T) {
		lookPath = func(string) (string, error) { return "", errors.New("not found") }
		info := detectNode()
		if info.Available {
			t.Fatal("expected unavailable when node missing")
		}
		if info.Reason == "" {
			t.Error("expected a reason")
		}
	})

	t.Run("too old", func(t *testing.T) {
		lookPath = func(string) (string, error) { return "/usr/bin/node", nil }
		runVersion = func(string) (string, error) { return "v16.0.0\n", nil }
		info := detectNode()
		if info.Available {
			t.Fatal("expected unavailable for old node")
		}
		if info.Major != 16 {
			t.Errorf("major = %d, want 16", info.Major)
		}
	})

	t.Run("ok", func(t *testing.T) {
		lookPath = func(string) (string, error) { return "/usr/bin/node", nil }
		runVersion = func(string) (string, error) { return "v20.19.0\n", nil }
		info := detectNode()
		if !info.Available {
			t.Fatalf("expected available, reason=%q", info.Reason)
		}
		if info.Major != 20 {
			t.Errorf("major = %d, want 20", info.Major)
		}
	})
}
