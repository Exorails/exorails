//go:build !linux

package connect

import (
	"runtime"
	"time"
)

type hostMetricsReader struct{}

func newHostMetricsReader() *hostMetricsReader { return &hostMetricsReader{} }

func (r *hostMetricsReader) read() HostMetrics {
	return HostMetrics{
		CPUCores:  runtime.NumCPU(),
		SampledAt: time.Now().UTC(),
	}
}
