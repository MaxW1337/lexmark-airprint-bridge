package metrics

import (
	"fmt"
	"net/http"
	"sync/atomic"
)

// Registry exposes Prometheus-compatible counters and gauges without external dependencies.
type Registry struct {
	JobsTotal         atomic.Int64
	JobsCompleted     atomic.Int64
	JobsFailed        atomic.Int64
	JobsCanceled      atomic.Int64
	JobsFallbackRAW   atomic.Int64
	JobsRetriesTotal  atomic.Int64
	BytesReceived     atomic.Int64
	BytesSent         atomic.Int64
	JobDurationMsSum  atomic.Int64
	DiscoveryRuns     atomic.Int64
	DiscoveryErrors   atomic.Int64
	PrintersGauge     atomic.Int64
	QueueDepthGauge   atomic.Int64
	SpoolBytesGauge   atomic.Int64
	IPPRequestsTotal  atomic.Int64
	ActiveIPPRequests atomic.Int64
}

// Handler serves Prometheus text exposition format.
func (r *Registry) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = fmt.Fprintf(w,
			"# HELP airprint_jobs_total Total number of received print jobs.\n"+
				"# TYPE airprint_jobs_total counter\n"+
				"airprint_jobs_total %d\n"+
				"# HELP airprint_jobs_completed_total Total completed print jobs.\n"+
				"# TYPE airprint_jobs_completed_total counter\n"+
				"airprint_jobs_completed_total %d\n"+
				"# HELP airprint_jobs_failed_total Total failed print jobs.\n"+
				"# TYPE airprint_jobs_failed_total counter\n"+
				"airprint_jobs_failed_total %d\n"+
				"# HELP airprint_jobs_canceled_total Total canceled print jobs.\n"+
				"# TYPE airprint_jobs_canceled_total counter\n"+
				"airprint_jobs_canceled_total %d\n"+
				"# HELP airprint_jobs_fallback_raw_total Total jobs that fell back from IPP to RAW 9100.\n"+
				"# TYPE airprint_jobs_fallback_raw_total counter\n"+
				"airprint_jobs_fallback_raw_total %d\n"+
				"# HELP airprint_jobs_retries_total Total print job retry attempts.\n"+
				"# TYPE airprint_jobs_retries_total counter\n"+
				"airprint_jobs_retries_total %d\n"+
				"# HELP airprint_bytes_received_total Total bytes received from AirPrint clients.\n"+
				"# TYPE airprint_bytes_received_total counter\n"+
				"airprint_bytes_received_total %d\n"+
				"# HELP airprint_bytes_sent_total Total bytes sent to printers.\n"+
				"# TYPE airprint_bytes_sent_total counter\n"+
				"airprint_bytes_sent_total %d\n"+
				"# HELP airprint_job_duration_ms_sum Sum of print job durations in milliseconds.\n"+
				"# TYPE airprint_job_duration_ms_sum counter\n"+
				"airprint_job_duration_ms_sum %d\n"+
				"# HELP airprint_discovery_runs_total Total discovery scans executed.\n"+
				"# TYPE airprint_discovery_runs_total counter\n"+
				"airprint_discovery_runs_total %d\n"+
				"# HELP airprint_discovery_errors_total Total discovery scan errors.\n"+
				"# TYPE airprint_discovery_errors_total counter\n"+
				"airprint_discovery_errors_total %d\n"+
				"# HELP airprint_printers_configured Number of currently configured/discovered printers.\n"+
				"# TYPE airprint_printers_configured gauge\n"+
				"airprint_printers_configured %d\n"+
				"# HELP airprint_queue_depth Number of print jobs currently waiting in the persistent queue.\n"+
				"# TYPE airprint_queue_depth gauge\n"+
				"airprint_queue_depth %d\n"+
				"# HELP airprint_spool_bytes Bytes currently stored in the persistent spool directory.\n"+
				"# TYPE airprint_spool_bytes gauge\n"+
				"airprint_spool_bytes %d\n"+
				"# HELP airprint_ipp_requests_total Total IPP HTTP requests handled.\n"+
				"# TYPE airprint_ipp_requests_total counter\n"+
				"airprint_ipp_requests_total %d\n"+
				"# HELP airprint_ipp_requests_active Currently active IPP requests.\n"+
				"# TYPE airprint_ipp_requests_active gauge\n"+
				"airprint_ipp_requests_active %d\n",
			r.JobsTotal.Load(),
			r.JobsCompleted.Load(),
			r.JobsFailed.Load(),
			r.JobsCanceled.Load(),
			r.JobsFallbackRAW.Load(),
			r.JobsRetriesTotal.Load(),
			r.BytesReceived.Load(),
			r.BytesSent.Load(),
			r.JobDurationMsSum.Load(),
			r.DiscoveryRuns.Load(),
			r.DiscoveryErrors.Load(),
			r.PrintersGauge.Load(),
			r.QueueDepthGauge.Load(),
			r.SpoolBytesGauge.Load(),
			r.IPPRequestsTotal.Load(),
			r.ActiveIPPRequests.Load(),
		)
	}
}
