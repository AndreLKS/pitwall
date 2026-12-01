package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/pitwall/pitwall/internal/engine"
	"github.com/pitwall/pitwall/internal/protocol"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func envString(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func parseSessionID(subject string) string {
	parts := strings.Split(subject, ".")
	if len(parts) >= 3 {
		return parts[1]
	}
	return "default"
}

func main() {
	var (
		natsURL     = flag.String("nats-url", envString("NATS_URL", "nats://127.0.0.1:4222"), "NATS server URL")
		sessionID   = flag.String("session-id", envString("SESSION_ID", "interlagos_2023"), "Default session ID")
		httpAddr    = flag.String("http-addr", envString("HTTP_ADDR", ":8080"), "HTTP/WebSocket Hub listen address")
		metricsAddr = flag.String("metrics-addr", envString("METRICS_ADDR", ":9102"), "Prometheus metrics listen address")
		uiHz        = flag.Int("ui-hz", envInt("UI_HZ", 20), "Downsampled WebSocket broadcast frequency in Hz (RF-09)")
	)
	flag.Parse()

	if *uiHz <= 0 {
		*uiHz = 20
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	metrics := NewMetrics(prometheus.DefaultRegisterer)
	eng := engine.NewTrackEngine(*sessionID)
	hub := NewHub(metrics, logger)

	// Start Prometheus metrics server (:9102/metrics).
	metricsMux := http.NewServeMux()
	metricsMux.Handle("/metrics", promhttp.Handler())
	metricsMux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	metricsSrv := &http.Server{
		Addr:              *metricsAddr,
		Handler:           metricsMux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		logger.Info("metrics server listening", "addr", *metricsAddr)
		if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("metrics server error", "err", err)
		}
	}()

	// Start WebSocket Hub & REST snapshot API (:8080).
	apiSrv := &http.Server{
		Addr:              *httpAddr,
		Handler:           buildHandler(eng, hub, logger),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		logger.Info("track-engine WebSocket & API server listening", "addr", *httpAddr, "ui_hz", *uiHz)
		if err := apiSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("api server error", "err", err)
		}
	}()

	// Connect to NATS on the Hot Path (Core NATS subscription for sub-ms delivery).
	nc, err := nats.Connect(
		*natsURL,
		nats.Name("pitwall-track-engine"),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(500*time.Millisecond),
	)
	if err != nil {
		logger.Error("failed to connect to NATS", "url", *natsURL, "err", err)
		os.Exit(1)
	}
	defer nc.Close()

	var dirty atomic.Bool
	var latestSession atomic.Value
	latestSession.Store(*sessionID)

	sub, err := nc.Subscribe("telemetry.>", func(msg *nats.Msg) {
		start := time.Now()
		var pkt protocol.TelemetryPacket
		if err := protocol.Decode(msg.Data, &pkt); err != nil {
			metrics.DecodeErrors.Inc()
			return
		}

		sess := parseSessionID(msg.Subject)
		latestSession.Store(sess)

		res := eng.Process(sess, pkt)
		metrics.PacketsProcessed.Inc()
		metrics.ProcessDuration.Observe(time.Since(start).Seconds())
		dirty.Store(true)

		if res.LapCompleted != nil && res.LapCompleted.Valid {
			metrics.LapsCompleted.Inc()
			logger.Info(
				"lap completed",
				"car_id", res.LapCompleted.CarID,
				"lap", res.LapCompleted.LapNumber,
				"lap_time_ms", int64(res.LapCompleted.LapTimeMs),
				"personal_best", res.LapCompleted.IsPersonalBest,
				"session_best", res.LapCompleted.IsSessionBest,
			)
			if payload, err := marshalLapCompleted(res.LapCompleted); err == nil {
				hub.Broadcast(payload)
			}
		}

		if res.NewSessionReference != nil {
			metrics.ReferenceLapUpdates.Inc()
			logger.Info(
				"new session reference lap",
				"car_id", res.NewSessionReference.CarID,
				"lap", res.NewSessionReference.LapNumber,
				"lap_time_ms", int64(res.NewSessionReference.LapTimeMs),
				"buckets_5m", res.NewSessionReference.BucketCount,
			)
			if payload, err := marshalReferenceLap(eng.Snapshot()); err == nil && len(payload) > 0 {
				hub.Broadcast(payload)
			}
		}
	})
	if err != nil {
		logger.Error("failed subscribing to telemetry.>", "err", err)
		os.Exit(1)
	}
	if err := sub.SetPendingLimits(65536, 64*1024*1024); err != nil {
		logger.Warn("failed setting NATS pending limits", "err", err)
	}
	defer sub.Unsubscribe()

	logger.Info("track-engine subscribed to NATS hot path", "nats_url", *natsURL, "subject", "telemetry.>")

	// 20Hz downsampling broadcast loop (RF-09 Hot Path: 100Hz -> 20Hz).
	ticker := time.NewTicker(time.Second / time.Duration(*uiHz))
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			logger.Info("track-engine shutting down")
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = apiSrv.Shutdown(shutdownCtx)
			_ = metricsSrv.Shutdown(shutdownCtx)
			return

		case <-ticker.C:
			if !dirty.Swap(false) {
				continue
			}
			cars := eng.ActiveCars()
			metrics.ActiveCars.Set(float64(len(cars)))
			if hub.ClientCount() == 0 {
				continue
			}
			sess, _ := latestSession.Load().(string)
			payload, err := marshalFrame(sess, cars)
			if err != nil {
				logger.Warn("marshal telemetry frame failed", "err", err)
				continue
			}
			hub.Broadcast(payload)
			metrics.WSFramesBroadcast.Inc()
		}
	}
}
