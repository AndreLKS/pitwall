package main

import (
	"github.com/prometheus/client_golang/prometheus"
)

type Metrics struct {
	PacketsReceived  prometheus.Counter
	PacketsPublished prometheus.Counter
	PacketsDropped   *prometheus.CounterVec
	BytesReceived    prometheus.Counter
	QueueDepth       prometheus.Gauge
	IngestDuration   prometheus.Histogram
}

func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		PacketsReceived: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pitwall_udp_packets_received_total",
			Help: "Total number of UDP telemetry datagrams read from the socket.",
		}),
		PacketsPublished: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pitwall_udp_packets_published_total",
			Help: "Total number of telemetry packets published to NATS JetStream.",
		}),
		PacketsDropped: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "pitwall_udp_packets_dropped_total",
			Help: "Total number of dropped UDP telemetry packets by reason.",
		}, []string{"reason"}),
		BytesReceived: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pitwall_udp_bytes_received_total",
			Help: "Total UDP payload bytes read from the socket.",
		}),
		QueueDepth: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "pitwall_udp_queue_depth",
			Help: "Current number of datagrams queued between the UDP reader and NATS publishers.",
		}),
		IngestDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "pitwall_udp_ingest_duration_seconds",
			Help:    "End-to-end latency from UDP socket read to NATS publish enqueue.",
			Buckets: []float64{0.00005, 0.0001, 0.00025, 0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1},
		}),
	}

	reg.MustRegister(
		m.PacketsReceived,
		m.PacketsPublished,
		m.PacketsDropped,
		m.BytesReceived,
		m.QueueDepth,
		m.IngestDuration,
	)

	// Pre-initialize drop reason label series so dashboards see 0 instead of "No data".
	for _, reason := range []string{"queue_full", "decode_error", "nats_publish_error", "nats_async_error"} {
		m.PacketsDropped.WithLabelValues(reason).Add(0)
	}

	return m
}
