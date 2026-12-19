// SPDX-License-Identifier: MIT

// Package metrics holds Lorehouse's Prometheus collectors. They are served on a
// separate listener that the homelab proxy never routes to.
package metrics

import (
	"net/http"
	"strconv"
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
