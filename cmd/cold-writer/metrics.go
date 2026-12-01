package main

import (
	"github.com/prometheus/client_golang/prometheus"
)

type Metrics struct {
	PacketsConsumed    prometheus.Counter
	PacketsWritten     prometheus.Counter
	DecodeErrors       prometheus.Counter
	BatchesWritten     prometheus.Counter
	WriteErrors        prometheus.Counter
	BatchWriteDuration prometheus.Histogram
	BatchSize          prometheus.Histogram
}

func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		PacketsConsumed: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pitwall_cold_packets_consumed_total",
			Help: "Total raw telemetry messages pulled from NATS JetStream by cold-writer.",
		}),
		PacketsWritten: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pitwall_cold_packets_written_total",
			Help: "Total raw telemetry rows persisted into QuestDB.",
		}),
		DecodeErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pitwall_cold_decode_errors_total",
			Help: "Total telemetry messages that failed binary decoding in cold-writer.",
		}),
		BatchesWritten: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pitwall_cold_batches_written_total",
			Help: "Total ILP batches committed to QuestDB.",
		}),
		WriteErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pitwall_cold_write_errors_total",
			Help: "Total failed batch write attempts to QuestDB.",
		}),
		BatchWriteDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "pitwall_cold_batch_write_duration_seconds",
			Help:    "HTTP ILP batch commit latency to QuestDB.",
			Buckets: []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0},
		}),
		BatchSize: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "pitwall_cold_batch_size",
			Help:    "Number of telemetry rows per QuestDB ILP batch.",
			Buckets: []float64{1, 10, 50, 100, 250, 500, 1000, 2000, 5000},
		}),
	}

	reg.MustRegister(
		m.PacketsConsumed,
		m.PacketsWritten,
		m.DecodeErrors,
		m.BatchesWritten,
		m.WriteErrors,
		m.BatchWriteDuration,
		m.BatchSize,
	)

	return m
}
