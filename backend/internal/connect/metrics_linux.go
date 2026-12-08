//go:build linux

package connect

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// hostMetricsReader computes CPU usage between two reads of /proc/stat and
// reads memory (/proc/meminfo), load average (/proc/loadavg) and root disk
// usage (statfs). Pure stdlib, zero CGO, safe under ProtectSystem=strict.
type hostMetricsReader struct {
	proc string // /proc
	disk string // mount point measured, /

	mu              sync.Mutex
	lastIdle, lastT uint64
}

func newHostMetricsReader() *hostMetricsReader {
	r := &hostMetricsReader{proc: "/proc", disk: "/"}
	// Seed initial /proc/stat totals so the first reported sample is a short delta.
	_ = r.cpu()
	return r
}

func (r *hostMetricsReader) read() HostMetrics {
	memPct, memUsedMB, memTotalMB := r.mem()
	diskPct, diskUsedGB, diskTotalGB := r.diskUse()
	return HostMetrics{
		CPUPct:      r.cpu(),
		CPUCores:    runtime.NumCPU(),
		Load1:       r.load(),
		MemPct:      memPct,
		MemUsedMB:   memUsedMB,
		MemTotalMB:  memTotalMB,
		DiskPct:     diskPct,
		DiskUsedGB:  diskUsedGB,
		DiskTotalGB: diskTotalGB,
		SampledAt:   time.Now().UTC(),
	}
}

func (r *hostMetricsReader) cpu() float64 {
	b, err := os.ReadFile(filepath.Join(r.proc, "stat"))
	if err != nil {
		return 0
	}
	line, _, _ := bytes.Cut(b, []byte("\n"))
	f := strings.Fields(string(line))
	if len(f) < 5 || f[0] != "cpu" {
		return 0
	}
	var total, idle uint64
	for i, s := range f[1:] {
		v, _ := strconv.ParseUint(s, 10, 64)
		if i >= 8 {
			break
		}
		total += v
		if i == 3 || i == 4 { // idle, iowait
			idle += v
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	prevT, prevIdle := r.lastT, r.lastIdle
	r.lastT, r.lastIdle = total, idle
	if prevT == 0 || total <= prevT || idle < prevIdle {
		if total == 0 {
			return 0
		}
		return clampPct(100 * float64(total-idle) / float64(total))
	}
	dt, di := total-prevT, idle-prevIdle
	if di > dt {
		return 0
	}
	return clampPct(100 * float64(dt-di) / float64(dt))
}

func (r *hostMetricsReader) mem() (pct float64, usedMB, totalMB int64) {
	f, err := os.Open(filepath.Join(r.proc, "meminfo"))
	if err != nil {
		return 0, 0, 0
	}
	defer f.Close()
	var totalKB, availKB, freeKB, buffersKB, cachedKB float64
	var hasAvail bool
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		n, _ := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 64)
		switch k {
		case "MemTotal":
			totalKB = n
		case "MemAvailable":
			availKB = n
			hasAvail = true
		case "MemFree":
			freeKB = n
		case "Buffers":
			buffersKB = n
		case "Cached":
			cachedKB = n
		}
	}
	if totalKB <= 0 {
		return 0, 0, 0
	}
	if !hasAvail {
		availKB = freeKB + buffersKB + cachedKB
	}
	usedKB := totalKB - availKB
	if usedKB < 0 {
		usedKB = 0
	}
	return clampPct(100 * usedKB / totalKB), int64(usedKB / 1024), int64(totalKB / 1024)
}

func (r *hostMetricsReader) diskUse() (pct, usedGB, totalGB float64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(r.disk, &st); err != nil {
		return 0, 0, 0
	}
	bsize := float64(st.Bsize)
	totalBytes := float64(st.Blocks) * bsize
	freeBytes := float64(st.Bavail) * bsize
	if totalBytes <= 0 {
		return 0, 0, 0
	}
	usedBytes := totalBytes - float64(st.Bfree)*bsize
	if usedBytes < 0 {
		usedBytes = 0
	}
	const gib = 1024 * 1024 * 1024
	denom := usedBytes + freeBytes
	if denom <= 0 {
		return 0, round1(usedBytes / gib), round1(totalBytes / gib)
	}
	return clampPct(100 * usedBytes / denom), round1(usedBytes / gib), round1(totalBytes / gib)
}

func (r *hostMetricsReader) load() float64 {
	b, err := os.ReadFile(filepath.Join(r.proc, "loadavg"))
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(f[0], 64)
	if v < 0 {
		return 0
	}
	return round2(v)
}
