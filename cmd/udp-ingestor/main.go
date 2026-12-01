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
	"syscall"
	"time"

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

func main() {
	var (
		udpAddr        = flag.String("udp-addr", envString("UDP_ADDR", ":20777"), "UDP listen address")
		natsURL        = flag.String("nats-url", envString("NATS_URL", "nats://127.0.0.1:4222"), "NATS server URL")
		sessionID      = flag.String("session-id", envString("SESSION_ID", "interlagos_2024"), "Session ID used in NATS subject telemetry.<session_id>.<car_id>")
		metricsAddr    = flag.String("metrics-addr", envString("METRICS_ADDR", ":9101"), "HTTP address for Prometheus /metrics and /healthz")
		decoderAdapter = flag.String("decoder", envString("DECODER_ADAPTER", "native"), "Telemetry decoder adapter (native, acc, ams2)")
		workers        = flag.Int("workers", envInt("WORKERS", 4), "Number of NATS publisher worker goroutines")
		queueSize      = flag.Int("queue-size", envInt("QUEUE_SIZE", 16384), "Internal bounded packet buffer size")
		udpReadBuf     = flag.Int("udp-read-buffer", envInt("UDP_READ_BUFFER_BYTES", 4*1024*1024), "OS UDP socket receive buffer size in bytes")
	)
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	decoder, err := protocol.NewDecoder(*decoderAdapter)
	if err != nil {
		logger.Error("invalid decoder adapter", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	metrics := NewMetrics(prometheus.DefaultRegisterer)

	pub, err := NewJetStreamPublisher(ctx, *natsURL, metrics, logger)
	if err != nil {
		logger.Error("failed to initialize NATS JetStream publisher", "err", err)
		os.Exit(1)
	}
	defer pub.Close()

	ingestor, err := NewIngestor(IngestorConfig{
		UDPAddr:            *udpAddr,
		SessionID:          *sessionID,
		Workers:            *workers,
		QueueSize:          *queueSize,
		UDPReadBufferBytes: *udpReadBuf,
		Decoder:            decoder,
	}, pub, metrics, logger)
	if err != nil {
		logger.Error("failed to initialize UDP ingestor", "err", err)
		os.Exit(1)
	}

	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})

	httpSrv := &http.Server{
		Addr:              *metricsAddr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		logger.Info("metrics server listening", "addr", *metricsAddr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("metrics server error", "err", err)
		}
	}()

	if err := ingestor.Run(ctx); err != nil {
		logger.Error("ingestor exited with error", "err", err)
		os.Exit(1)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}
