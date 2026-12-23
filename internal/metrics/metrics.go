// SPDX-License-Identifier: MIT

// Package metrics holds Lorehouse's Prometheus collectors. They are served on a
// separate listener that the homelab proxy never routes to.
package metrics

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Metrics struct {
	reg           *prometheus.Registry
	requests      *prometheus.CounterVec
	duration      *prometheus.HistogramVec
	rateLimited   *prometheus.CounterVec
	kiwixUp       prometheus.Gauge
	kiwixRestarts prometheus.Counter

	downloadBytes        prometheus.Counter
	downloadSpeed        prometheus.Gauge
	downloadETA          prometheus.Gauge
	downloadRatio        prometheus.Gauge
	diskFree             prometheus.Gauge
	lastRun              prometheus.Gauge
	lastRunOK            prometheus.Gauge
	lastRunOnce          sync.Once
	collectionsInstalled prometheus.Gauge

	indexProgress prometheus.Gauge
	indexBuilds   *prometheus.CounterVec
	indexSeconds  prometheus.Histogram
	indexesLoaded prometheus.Gauge

	mcpCalls    *prometheus.CounterVec
	mcpRejected *prometheus.CounterVec
}

func New() *Metrics {
	m := &Metrics{
		reg: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "lorehouse_http_requests_total",
			Help: "HTTP requests by route group and status code.",
		}, []string{"group", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "lorehouse_http_request_duration_seconds",
			Help:    "HTTP request latency by route group.",
			Buckets: prometheus.DefBuckets,
		}, []string{"group"}),
		rateLimited: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "lorehouse_rate_limited_total",
			Help: "Requests rejected by per-IP rate limits, by route group.",
		}, []string{"group"}),
		kiwixUp: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "lorehouse_kiwix_up",
			Help: "1 when kiwix-serve is running and answering, else 0.",
		}),
		kiwixRestarts: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "lorehouse_kiwix_restarts_total",
			Help: "Times kiwix-serve exited and was restarted.",
		}),
	}
	gauge := func(name, help string) prometheus.Gauge {
		return prometheus.NewGauge(prometheus.GaugeOpts{Name: name, Help: help})
	}
	m.downloadBytes = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "lorehouse_download_bytes_total", Help: "Bytes downloaded by the updater.",
	})
	m.downloadSpeed = gauge("lorehouse_download_bytes_per_second", "Combined download speed; 0 when idle.")
	m.downloadETA = gauge("lorehouse_download_eta_seconds", "Longest estimated time left among active, unpaused downloads.")
	m.downloadRatio = gauge("lorehouse_download_progress_ratio", "Fraction of bytes complete across active downloads.")
	m.diskFree = gauge("lorehouse_disk_free_bytes", "Free space in the data directory.")
	m.lastRun = gauge("lorehouse_update_last_run_timestamp_seconds", "When the last update run finished.")
	m.lastRunOK = gauge("lorehouse_update_last_run_success", "1 if the last update run succeeded, else 0.")
	m.collectionsInstalled = gauge("lorehouse_collections_installed", "ZIM files in the library.")
	// The last-run gauges are registered by the first RunFinished: a 0 before any run would read as a failure.
	m.reg.MustRegister(m.downloadBytes, m.downloadSpeed, m.downloadETA, m.downloadRatio, m.diskFree, m.collectionsInstalled)
	m.indexProgress = gauge("lorehouse_title_index_build_progress_ratio", "Fraction of the current title index build done; 0 when idle.")
	m.indexBuilds = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "lorehouse_title_index_builds_total", Help: "Title index builds by result.",
	}, []string{"result"})
	m.indexSeconds = prometheus.NewHistogram(prometheus.HistogramOpts{
		Name: "lorehouse_title_index_build_seconds", Help: "Time to build one title index.",
		Buckets: []float64{1, 5, 15, 30, 60, 120, 300, 600, 1800},
	})
	m.indexesLoaded = gauge("lorehouse_title_indexes_loaded", "Collections with an open title index.")
	m.reg.MustRegister(m.indexProgress, m.indexBuilds, m.indexSeconds, m.indexesLoaded)
	m.mcpCalls = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "lorehouse_mcp_tool_calls_total", Help: "MCP tool calls by tool and result.",
	}, []string{"tool", "result"})
	m.mcpRejected = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "lorehouse_mcp_rejected_total", Help: "MCP requests refused, by reason: disabled, origin, rate or concurrency.",
	}, []string{"reason"})
	m.reg.MustRegister(m.mcpCalls, m.mcpRejected)
	m.reg.MustRegister(m.requests, m.duration, m.rateLimited, m.kiwixUp, m.kiwixRestarts,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{Registry: m.reg})
}

func (m *Metrics) ObserveRequest(group string, code int, d time.Duration) {
	m.requests.WithLabelValues(group, strconv.Itoa(code)).Inc()
	m.duration.WithLabelValues(group).Observe(d.Seconds())
}

func (m *Metrics) RateLimited(group string) { m.rateLimited.WithLabelValues(group).Inc() }

func (m *Metrics) KiwixUp(up bool) {
	if up {
		m.kiwixUp.Set(1)
	} else {
		m.kiwixUp.Set(0)
	}
}

func (m *Metrics) KiwixRestarted() { m.kiwixRestarts.Inc() }

func (m *Metrics) DownloadProgress(delta, done, total int64, bytesPerSec, etaSeconds float64) {
	m.downloadBytes.Add(float64(delta))
	if done >= total {
		bytesPerSec, etaSeconds = 0, 0
	}
	m.downloadSpeed.Set(bytesPerSec)
	m.downloadETA.Set(etaSeconds)
	if total > 0 {
		m.downloadRatio.Set(float64(done) / float64(total))
	}
}

func (m *Metrics) DiskFree(bytes uint64) { m.diskFree.Set(float64(bytes)) }

func (m *Metrics) RunFinished(ok bool, at time.Time) {
	m.lastRunOnce.Do(func() { m.reg.MustRegister(m.lastRun, m.lastRunOK) })
	m.lastRun.Set(float64(at.Unix()))
	if ok {
		m.lastRunOK.Set(1)
	} else {
		m.lastRunOK.Set(0)
	}
	m.downloadSpeed.Set(0)
	m.downloadETA.Set(0)
}

func (m *Metrics) CollectionsInstalled(n int) { m.collectionsInstalled.Set(float64(n)) }

func (m *Metrics) IndexBuildProgress(ratio float64) { m.indexProgress.Set(ratio) }

func (m *Metrics) IndexBuilt(ok bool, took time.Duration) {
	if ok {
		m.indexBuilds.WithLabelValues("ok").Inc()
		m.indexSeconds.Observe(took.Seconds())
	} else {
		m.indexBuilds.WithLabelValues("failed").Inc()
	}
}

func (m *Metrics) IndexesLoaded(n int) { m.indexesLoaded.Set(float64(n)) }

func (m *Metrics) MCPToolCall(tool string, ok bool) {
	result := "ok"
	if !ok {
		result = "error"
	}
	m.mcpCalls.WithLabelValues(tool, result).Inc()
}

func (m *Metrics) MCPRejected(reason string) { m.mcpRejected.WithLabelValues(reason).Inc() }
