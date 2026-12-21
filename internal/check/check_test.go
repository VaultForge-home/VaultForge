package check

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell-script stand-in for restic")
	}
	dir := t.TempDir()
	pw := filepath.Join(dir, "pw")
	os.WriteFile(pw, []byte("0123456789abcdefXYZ"), 0o600)
	// a fake restic that prints a version
	restic := filepath.Join(dir, "restic")
	os.WriteFile(restic, []byte("#!/bin/sh\necho restic 0.18.1\n"), 0o755)
	cfg := filepath.Join(dir, "vf.yaml")
	os.WriteFile(cfg, []byte(`
server_name: t
data_dir: `+filepath.Join(dir, "state")+`
api: {insecure: true}
local: {path: `+filepath.Join(dir, "repo")+`}
restic: {binary: `+restic+`, password_file: `+pw+`}
jobs:
  - {id: nightly, kind: files, schedule: "0 2 * * *"}
  - {id: broken, kind: files, schedule: "not cron"}
`), 0o600)

	rs := Run(context.Background(), cfg, Options{SkipTargets: true})
	byName := map[string]Result{}
	for _, r := range rs {
		byName[r.Name] = r
	}
	if !byName["restic"].OK || !strings.Contains(byName["restic"].Detail, "0.18.1") {
		t.Errorf("restic check: %+v", byName["restic"])
	}
	if !byName["Job nightly"].OK || byName["Job broken"].OK {
		t.Errorf("job checks wrong: %+v %+v", byName["Job nightly"], byName["Job broken"])
	}
	if !byName["API certificates"].Warn {
		t.Error("insecure API should warn")
	}
	if Failed(rs) != 1 {
		t.Errorf("want exactly 1 failure, got %d: %+v", Failed(rs), rs)
	}
}

func TestCheckBadConfig(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bad.yaml")
	os.WriteFile(p, []byte("local:\n  path: /x\n targets: [\n"), 0o600)
	rs := Run(context.Background(), p, Options{})
	if len(rs) != 1 || rs[0].OK {
		t.Fatalf("bad YAML should fail on the config line only: %+v", rs)
	}
}
