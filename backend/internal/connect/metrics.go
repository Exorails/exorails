package connect

import (
	"math"
	"time"
)

// HostMetrics is a snapshot of the machine's CPU, memory and root disk load,
// reported periodically by exorails-connect to POST /v1/connect/metrics.
type HostMetrics struct {
	CPUPct      float64   `json:"cpuPct"`
	CPUCores    int       `json:"cpuCores"`
	Load1       float64   `json:"load1"`
	MemPct      float64   `json:"memPct"`
	MemUsedMB   int64     `json:"memUsedMb"`
	MemTotalMB  int64     `json:"memTotalMb"`
	DiskPct     float64   `json:"diskPct"`
	DiskUsedGB  float64   `json:"diskUsedGb"`
	DiskTotalGB float64   `json:"diskTotalGb"`
	SampledAt   time.Time `json:"sampledAt,omitzero"`
}

func round1(f float64) float64 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return math.Round(f*10) / 10
}

func round2(f float64) float64 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return math.Round(f*100) / 100
}

func clampPct(f float64) float64 {
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0
	}
	if f > 100 {
		return 100
	}
	return round1(f)
}
