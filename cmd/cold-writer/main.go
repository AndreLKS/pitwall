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

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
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
		natsURL       = flag.String("nats-url", envString("NATS_URL", "nats://127.0.0.1:4222"), "NATS JetStream URL")
		questdbURL    = flag.String("questdb-url", envString("QUESTDB_HTTP_URL", "http://127.0.0.1:9000"), "QuestDB HTTP base URL for ILP /write")
		tableName     = flag.String("table", envString("QUESTDB_TABLE", "race_telemetry"), "QuestDB target table name")
		consumerName  = flag.String("consumer", envString("NATS_CONSUMER", "cold-writer"), "Durable JetStream pull consumer name")
		batchSize     = flag.Int("batch-size", envInt("BATCH_SIZE", 1000), "Maximum packets per QuestDB ILP batch")
		flushMs       = flag.Int("flush-ms", envInt("FLUSH_MS", 250), "Maximum wait in ms before flushing a partial batch")
		metricsAddr   = flag.String("metrics-addr", envString("METRICS_ADDR", ":9103"), "HTTP address for Prometheus /metrics and /healthz")
	)
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	metrics := NewMetrics(prometheus.DefaultRegisterer)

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

	nc, err := nats.Connect(
		*natsURL,
		nats.Name("pitwall-cold-writer"),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(500*time.Millisecond),
	)
	if err != nil {
		logger.Error("failed to connect to NATS", "url", *natsURL, "err", err)
		os.Exit(1)
	}
	defer nc.Close()

	js, err := jetstream.New(nc)
	if err != nil {
		logger.Error("failed to initialize JetStream", "err", err)
		os.Exit(1)
	}

	// Ensure TELEMETRY stream exists even if cold-writer starts before udp-ingestor.
	streamCtx, cancelStream := context.WithTimeout(ctx, 10*time.Second)
	stream, err := js.CreateOrUpdateStream(streamCtx, jetstream.StreamConfig{
		Name:        "TELEMETRY",
		Description: "PitWall high-frequency raw binary telemetry stream (60Hz-100Hz)",
		Subjects:    []string{"telemetry.>"},
		Retention:   jetstream.LimitsPolicy,
		Storage:     jetstream.FileStorage,
		MaxAge:      24 * time.Hour,
		MaxBytes:    2 * 1024 * 1024 * 1024,
		Discard:     jetstream.DiscardOld,
	})
	cancelStream()
	if err != nil {
		logger.Error("failed to ensure TELEMETRY stream", "err", err)
		os.Exit(1)
	}

	consCtx, cancelCons := context.WithTimeout(ctx, 10*time.Second)
	consumer, err := stream.CreateOrUpdateConsumer(consCtx, jetstream.ConsumerConfig{
		Durable:       *consumerName,
		FilterSubject: "telemetry.>",
		DeliverPolicy: jetstream.DeliverAllPolicy,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       30 * time.Second,
		MaxAckPending: 16384,
	})
	cancelCons()
	if err != nil {
		logger.Error("failed to create durable JetStream consumer", "consumer", *consumerName, "err", err)
		os.Exit(1)
	}

	qdb := NewQuestDBWriter(*questdbURL)
	for attempt := 1; attempt <= 20; attempt++ {
		ddlCtx, cancelDDL := context.WithTimeout(ctx, 5*time.Second)
		err = qdb.EnsureTable(ddlCtx, *tableName)
		cancelDDL()
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			os.Exit(0)
		}
		logger.Warn("waiting for QuestDB to be ready for WAL table creation", "attempt", attempt, "err", err)
		time.Sleep(1 * time.Second)
	}
	if err != nil {
		logger.Error("failed ensuring QuestDB WAL table", "table", *tableName, "err", err)
		os.Exit(1)
	}
	flushInterval := time.Duration(*flushMs) * time.Millisecond

	logger.Info(
		"cold-writer started",
		"nats_url", *natsURL,
		"questdb_url", *questdbURL,
		"table", *tableName,
		"consumer", *consumerName,
		"batch_size", *batchSize,
		"flush_interval", flushInterval,
	)

	ilpBuf := make([]byte, 0, (*batchSize)*256)
	ackBatch := make([]jetstream.Msg, 0, *batchSize)
	var pkt protocol.TelemetryPacket

	for ctx.Err() == nil {
		msgBatch, err := consumer.Fetch(*batchSize, jetstream.FetchMaxWait(flushInterval))
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			logger.Warn("jetstream fetch error", "err", err)
			time.Sleep(250 * time.Millisecond)
			continue
		}

		ilpBuf = ilpBuf[:0]
		ackBatch = ackBatch[:0]

		for msg := range msgBatch.Messages() {
			metrics.PacketsConsumed.Inc()
			if err := protocol.Decode(msg.Data(), &pkt); err != nil {
				metrics.DecodeErrors.Inc()
				_ = msg.Term()
				continue
			}

			tsNs := time.Now().UnixNano()
			if meta, err := msg.Metadata(); err == nil && !meta.Timestamp.IsZero() {
				tsNs = meta.Timestamp.UnixNano()
			}
			sessionID := ParseSessionFromSubject(msg.Subject())
			ilpBuf = AppendILPLine(ilpBuf, *tableName, sessionID, pkt, tsNs)
			ackBatch = append(ackBatch, msg)
		}

		if err := msgBatch.Error(); err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, nats.ErrTimeout) {
			logger.Warn("jetstream batch iteration error", "err", err)
		}

		if len(ackBatch) == 0 {
			continue
		}

		writeStart := time.Now()
		writeCtx, cancelWrite := context.WithTimeout(context.Background(), 10*time.Second)
		err = qdb.WriteBatch(writeCtx, ilpBuf)
		cancelWrite()

		if err != nil {
			metrics.WriteErrors.Inc()
			logger.Error("failed writing batch to QuestDB, redelivering via NAK", "rows", len(ackBatch), "err", err)
			for _, m := range ackBatch {
				_ = m.NakWithDelay(500 * time.Millisecond)
			}
			time.Sleep(500 * time.Millisecond)
			continue
		}

		metrics.BatchWriteDuration.Observe(time.Since(writeStart).Seconds())
		metrics.BatchSize.Observe(float64(len(ackBatch)))
		metrics.BatchesWritten.Inc()
		metrics.PacketsWritten.Add(float64(len(ackBatch)))

		for _, m := range ackBatch {
			_ = m.Ack()
		}
	}

	logger.Info("cold-writer shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}
