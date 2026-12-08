//go:build linux

package connect

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHostMetricsReaderLinux(t *testing.T) {
	proc := t.TempDir()
	// First /proc/stat sample: total = 1000, idle+iowait = 800
	if err := os.WriteFile(filepath.Join(proc, "stat"), []byte("cpu  100 0 100 750 50 0 0 0 0 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proc, "meminfo"), []byte("MemTotal:       16777216 kB\nMemAvailable:    8388608 kB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proc, "loadavg"), []byte("1.25 0.90 0.70 1/200 1234\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := &hostMetricsReader{proc: proc, disk: "/"}
	first := r.read()
	if first.CPUPct != 20 {
		t.Fatalf("first cpuPct = %v, want 20", first.CPUPct)
	}
	if first.MemPct != 50 || first.MemUsedMB != 8192 || first.MemTotalMB != 16384 {
		t.Fatalf("mem = %+v", first)
	}
	if first.Load1 != 1.25 {
		t.Fatalf("load1 = %v, want 1.25", first.Load1)
	}
	if first.CPUCores <= 0 || first.DiskTotalGB <= 0 {
		t.Fatalf("expected cores and root disk stats, got %+v", first)
	}

	// Second /proc/stat sample: +200 total, +50 idle => 75% CPU delta.
	if err := os.WriteFile(filepath.Join(proc, "stat"), []byte("cpu  200 0 150 800 50 0 0 0 0 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	second := r.read()
	if second.CPUPct != 75 {
		t.Fatalf("delta cpuPct = %v, want 75", second.CPUPct)
	}
}
