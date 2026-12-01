package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/pitwall/pitwall/internal/protocol"
	"github.com/prometheus/client_golang/prometheus"
)

type publishedMsg struct {
	subject string
	payload [protocol.PacketSize]byte
}

type mockPublisher struct {
	mu   sync.Mutex
	msgs []publishedMsg
}

func (m *mockPublisher) Publish(subject string, payload []byte) error {
	var msg publishedMsg
	msg.subject = subject
	copy(msg.payload[:], payload)
	m.mu.Lock()
	m.msgs = append(m.msgs, msg)
	m.mu.Unlock()
	return nil
}

func (m *mockPublisher) Flush(_ context.Context) error { return nil }

func (m *mockPublisher) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.msgs)
}

func TestIngestorZeroLossBurst(t *testing.T) {
	reg := prometheus.NewRegistry()
	metrics := NewMetrics(reg)
	pub := &mockPublisher{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	ing, err := NewIngestor(IngestorConfig{
		UDPAddr:            "127.0.0.1:0",
		SessionID:          "interlagos_test",
		Workers:            4,
		QueueSize:          4096,
		UDPReadBufferBytes: 2 * 1024 * 1024,
	}, pub, metrics, logger)
	if err != nil {
		t.Fatalf("NewIngestor error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- ing.Run(ctx)
	}()

	conn, err := net.Dial("udp", ing.LocalAddr().String())
	if err != nil {
		cancel()
		t.Fatalf("net.Dial udp error: %v", err)
	}
	defer conn.Close()

	const totalPackets = 1000
	var buf [protocol.PacketSize]byte
	for i := 0; i < totalPackets; i++ {
		pkt := protocol.TelemetryPacket{
			SessionTimestampMs: uint64(i * 16),
			CarID:              uint16((i % 20) + 1),
			LapNumber:          1,
			LapDistanceMeters:  float32(i) * 4.2,
			SpeedKmh:           290.5,
			RPM:                11400,
			Gear:               7,
			Throttle:           100,
			Brake:              0,
			Reserved:           [2]byte{protocol.ProtocolVersion, 0},
		}
		pkt.EncodeArray(&buf)
		if _, err := conn.Write(buf[:]); err != nil {
			t.Fatalf("udp write error at %d: %v", i, err)
		}
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if pub.count() == totalPackets {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("ing.Run error: %v", err)
	}

	if got := pub.count(); got != totalPackets {
		t.Fatalf("published = %d, want %d (dropped=%d)", got, totalPackets, ing.droppedCount.Load())
	}

	// Verify subject partitioning and payload round-trip across all concurrent workers.
	pub.mu.Lock()
	defer pub.mu.Unlock()
	perCar := make(map[uint16]int, 20)
	for i, msg := range pub.msgs {
		var decoded protocol.TelemetryPacket
		if err := protocol.Decode(msg.payload[:], &decoded); err != nil {
			t.Fatalf("Decode published payload[%d] error: %v", i, err)
		}
		wantSubject := protocol.Subject("interlagos_test", decoded.CarID)
		if msg.subject != wantSubject {
			t.Fatalf("msg[%d] subject = %q, want %q", i, msg.subject, wantSubject)
		}
		if decoded.SpeedKmh != 290.5 {
			t.Fatalf("msg[%d] speed = %v, want 290.5", i, decoded.SpeedKmh)
		}
		perCar[decoded.CarID]++
	}
	for carID := uint16(1); carID <= 20; carID++ {
		if perCar[carID] != totalPackets/20 {
			t.Fatalf("car #%d received %d messages, want %d", carID, perCar[carID], totalPackets/20)
		}
	}
}
