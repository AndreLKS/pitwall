package main

import (
	"github.com/prometheus/client_golang/prometheus"
)

type Metrics struct {
	PacketsProcessed    prometheus.Counter
	DecodeErrors        prometheus.Counter
	LapsCompleted       prometheus.Counter
	ReferenceLapUpdates prometheus.Counter
	WSFramesBroadcast   prometheus.Counter
	WSDroppedMessages   prometheus.Counter
	WSConnectionsActive prometheus.Gauge
	ActiveCars          prometheus.Gauge
	ProcessDuration     prometheus.Histogram
}

func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		PacketsProcessed: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pitwall_engine_packets_processed_total",
			Help: "Total telemetry packets processed by the Track Engine.",
		}),
		DecodeErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pitwall_engine_decode_errors_total",
			Help: "Total NATS telemetry messages that failed decoding.",
		}),
		LapsCompleted: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pitwall_engine_laps_completed_total",
			Help: "Total valid laps completed across all cars.",
		}),
		ReferenceLapUpdates: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pitwall_engine_reference_laps_updated_total",
			Help: "Total times the session Reference Lap was improved.",
		}),
		WSFramesBroadcast: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pitwall_engine_ws_frames_broadcast_total",
			Help: "Total downsampled telemetry frames broadcast to WebSocket clients.",
		}),
		WSDroppedMessages: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pitwall_engine_ws_dropped_messages_total",
			Help: "Total WebSocket messages dropped due to slow clients.",
		}),
		WSConnectionsActive: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "pitwall_engine_ws_connections_active",
			Help: "Current number of active Pit Wall WebSocket connections.",
		}),
		ActiveCars: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "pitwall_engine_active_cars",
			Help: "Current number of cars tracked in memory.",
		}),
		ProcessDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "pitwall_engine_process_duration_seconds",
			Help:    "Processing latency per packet inside the Track Engine hot path.",
			Buckets: []float64{0.000005, 0.00001, 0.000025, 0.00005, 0.0001, 0.00025, 0.0005, 0.001, 0.005, 0.01, 0.05},
		}),
	}

	reg.MustRegister(
		m.PacketsProcessed,
		m.DecodeErrors,
		m.LapsCompleted,
		m.ReferenceLapUpdates,
		m.WSFramesBroadcast,
		m.WSDroppedMessages,
		m.WSConnectionsActive,
		m.ActiveCars,
		m.ProcessDuration,
	)

	return m
}
