package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/pitwall/pitwall/internal/protocol"
)

const maxDatagramSize = 1024

// Publisher abstracts NATS JetStream publishing so the ingestor pipeline is unit-testable.
type Publisher interface {
	Publish(subject string, payload []byte) error
	Flush(ctx context.Context) error
}

// JetStreamPublisher publishes raw 64-byte packets asynchronously to NATS JetStream.
type JetStreamPublisher struct {
	nc *nats.Conn
	js jetstream.JetStream
}

func NewJetStreamPublisher(ctx context.Context, natsURL string, metrics *Metrics, logger *slog.Logger) (*JetStreamPublisher, error) {
	nc, err := nats.Connect(
		natsURL,
		nats.Name("pitwall-udp-ingestor"),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(500*time.Millisecond),
	)
	if err != nil {
		return nil, fmt.Errorf("connect nats (%s): %w", natsURL, err)
	}

	js, err := jetstream.New(
		nc,
		jetstream.WithPublishAsyncMaxPending(8192),
		jetstream.WithPublishAsyncErrHandler(func(_ jetstream.JetStream, msg *nats.Msg, err error) {
			metrics.PacketsDropped.WithLabelValues("nats_async_error").Inc()
			logger.Warn("nats async publish error", "subject", msg.Subject, "err", err)
		}),
	)
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("init jetstream: %w", err)
	}

	// Ensure the TELEMETRY stream exists and captures telemetry.<session_id>.<car_id>.
	streamCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err = js.CreateOrUpdateStream(streamCtx, jetstream.StreamConfig{
		Name:        "TELEMETRY",
		Description: "PitWall high-frequency raw binary telemetry stream (60Hz-100Hz)",
		Subjects:    []string{"telemetry.>"},
		Retention:   jetstream.LimitsPolicy,
		Storage:     jetstream.FileStorage,
		MaxAge:      24 * time.Hour,
		MaxBytes:    2 * 1024 * 1024 * 1024, // 2 GiB cap for local safety
		Discard:     jetstream.DiscardOld,
	})
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("ensure TELEMETRY stream: %w", err)
	}

	return &JetStreamPublisher{nc: nc, js: js}, nil
}

func (p *JetStreamPublisher) Publish(subject string, payload []byte) error {
	_, err := p.js.PublishAsync(subject, payload)
	return err
}

func (p *JetStreamPublisher) Flush(ctx context.Context) error {
	select {
	case <-p.js.PublishAsyncComplete():
	case <-ctx.Done():
		return ctx.Err()
	}
	return p.nc.FlushWithContext(ctx)
}

func (p *JetStreamPublisher) Close() {
	p.nc.Close()
}

type rawDatagram struct {
	buf        [maxDatagramSize]byte
	n          int
	receivedAt time.Time
}

type IngestorConfig struct {
	UDPAddr            string
	SessionID          string
	Workers            int
	QueueSize          int
	UDPReadBufferBytes int
	Decoder            protocol.Decoder
}

type Ingestor struct {
	cfg     IngestorConfig
	pub     Publisher
	metrics *Metrics
	logger  *slog.Logger

	pool  sync.Pool
	queue chan *rawDatagram
	conn  *net.UDPConn

	receivedCount  atomic.Uint64
	publishedCount atomic.Uint64
	droppedCount   atomic.Uint64
}

func NewIngestor(cfg IngestorConfig, pub Publisher, metrics *Metrics, logger *slog.Logger) (*Ingestor, error) {
	if cfg.Workers <= 0 {
		cfg.Workers = 4
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = 16384
	}
	if cfg.UDPReadBufferBytes <= 0 {
		cfg.UDPReadBufferBytes = 4 * 1024 * 1024
	}
	if cfg.Decoder == nil {
		cfg.Decoder = protocol.NativeBinaryDecoder{}
	}
	if cfg.SessionID == "" {
		cfg.SessionID = "default"
	}

	udpAddr, err := net.ResolveUDPAddr("udp", cfg.UDPAddr)
	if err != nil {
		return nil, fmt.Errorf("resolve udp addr %q: %w", cfg.UDPAddr, err)
	}

	conn, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		return nil, fmt.Errorf("listen udp %q: %w", cfg.UDPAddr, err)
	}

	if err := conn.SetReadBuffer(cfg.UDPReadBufferBytes); err != nil {
		logger.Warn("failed to enlarge UDP OS receive buffer", "bytes", cfg.UDPReadBufferBytes, "err", err)
	}

	ing := &Ingestor{
		cfg:     cfg,
		pub:     pub,
		metrics: metrics,
		logger:  logger,
		queue:   make(chan *rawDatagram, cfg.QueueSize),
		conn:    conn,
	}
	ing.pool.New = func() any {
		return new(rawDatagram)
	}
	return ing, nil
}

// LocalAddr returns the bound UDP listener address (useful in tests using ":0").
func (ing *Ingestor) LocalAddr() net.Addr {
	return ing.conn.LocalAddr()
}

// Run executes the non-blocking UDP reader loop and worker pool until ctx is cancelled.
func (ing *Ingestor) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	for i := 0; i < ing.cfg.Workers; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			ing.workerLoop(workerID)
		}(i)
	}

	// Unblock ReadFromUDP when context is cancelled.
	stopCh := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = ing.conn.Close()
		case <-stopCh:
		}
	}()

	ing.logger.Info(
		"udp ingestor listening",
		"udp_addr", ing.conn.LocalAddr().String(),
		"session_id", ing.cfg.SessionID,
		"decoder", ing.cfg.Decoder.Name(),
		"workers", ing.cfg.Workers,
		"queue_size", ing.cfg.QueueSize,
	)

	// Tight non-blocking UDP read loop: never waits on NATS or heavy processing.
	for {
		dg := ing.pool.Get().(*rawDatagram)
		n, _, err := ing.conn.ReadFromUDP(dg.buf[:])
		if err != nil {
			ing.pool.Put(dg)
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}
			ing.logger.Warn("udp read error", "err", err)
			continue
		}

		dg.n = n
		dg.receivedAt = time.Now()
		ing.receivedCount.Add(1)
		ing.metrics.PacketsReceived.Inc()
		ing.metrics.BytesReceived.Add(float64(n))

		select {
		case ing.queue <- dg:
			ing.metrics.QueueDepth.Set(float64(len(ing.queue)))
		default:
			ing.droppedCount.Add(1)
			ing.metrics.PacketsDropped.WithLabelValues("queue_full").Inc()
			ing.pool.Put(dg)
		}
	}

	close(stopCh)
	close(ing.queue)
	wg.Wait()
	ing.metrics.QueueDepth.Set(0)

	flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := ing.pub.Flush(flushCtx); err != nil {
		ing.logger.Warn("error flushing publisher on shutdown", "err", err)
	}

	ing.logger.Info(
		"udp ingestor stopped",
		"received", ing.receivedCount.Load(),
		"published", ing.publishedCount.Load(),
		"dropped", ing.droppedCount.Load(),
	)
	return nil
}

func (ing *Ingestor) workerLoop(_ int) {
	var (
		pkt        protocol.TelemetryPacket
		canonical  [protocol.PacketSize]byte
		subjectBuf = make([]byte, 0, 64)
		isNative   = ing.cfg.Decoder.Name() == "native"
	)

	for dg := range ing.queue {
		ing.metrics.QueueDepth.Set(float64(len(ing.queue)))

		if err := ing.cfg.Decoder.Decode(dg.buf[:dg.n], &pkt); err != nil {
			ing.droppedCount.Add(1)
			ing.metrics.PacketsDropped.WithLabelValues("decode_error").Inc()
			ing.pool.Put(dg)
			continue
		}

		var payload []byte
		if isNative {
			payload = dg.buf[:protocol.PacketSize]
		} else {
			pkt.EncodeArray(&canonical)
			payload = canonical[:]
		}

		subjectBuf = protocol.AppendSubject(subjectBuf[:0], ing.cfg.SessionID, pkt.CarID)
		if err := ing.pub.Publish(string(subjectBuf), payload); err != nil {
			ing.droppedCount.Add(1)
			ing.metrics.PacketsDropped.WithLabelValues("nats_publish_error").Inc()
			ing.pool.Put(dg)
			continue
		}

		ing.publishedCount.Add(1)
		ing.metrics.PacketsPublished.Inc()
		ing.metrics.IngestDuration.Observe(time.Since(dg.receivedAt).Seconds())
		ing.pool.Put(dg)
	}
}
