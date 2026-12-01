package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pitwall/pitwall/internal/engine"
	"github.com/pitwall/pitwall/internal/protocol"
	"github.com/prometheus/client_golang/prometheus"
)

func TestTrackEngineWebSocketSnapshotAndLiveDeltaBroadcast(t *testing.T) {
	reg := prometheus.NewRegistry()
	metrics := NewMetrics(reg)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	eng := engine.NewTrackEngine("interlagos_ws")
	hub := NewHub(metrics, logger)
	srv := httptest.NewServer(buildHandler(eng, hub, logger))
	defer srv.Close()

	// Seed a complete 70.000s reference lap (4300m) for Car #1.
	const steps = 4200
	for i := 0; i < steps; i++ {
		frac := float64(i) / float64(steps)
		eng.Process("interlagos_ws", protocol.TelemetryPacket{
			SessionTimestampMs: uint64(math.Round(frac * 70_000.0)),
			CarID:              1,
			LapNumber:          1,
			LapDistanceMeters:  float32(frac * 4300.0),
			SpeedKmh:           221.0,
			RPM:                11200,
			Gear:               6,
			Throttle:           100,
			PosX:               float32(100 * math.Cos(frac*2*math.Pi)),
			PosY:               float32(100 * math.Sin(frac*2*math.Pi)),
		})
	}
	// Cross line into Lap 2.
	eng.Process("interlagos_ws", protocol.TelemetryPacket{
		SessionTimestampMs: 70_000,
		CarID:              1,
		LapNumber:          2,
		LapDistanceMeters:  0,
	})
	// Advance halfway through Lap 2, 500ms faster (-500ms).
	eng.Process("interlagos_ws", protocol.TelemetryPacket{
		SessionTimestampMs: 70_000 + 34_500,
		CarID:              1,
		LapNumber:          2,
		LapDistanceMeters:  2150.0,
		SpeedKmh:           310.0,
		Gear:               8,
		Throttle:           100,
	})

	// 1. Verify REST /api/state returns Reference Lap & Live Delta.
	resp, err := http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatalf("GET /api/state error: %v", err)
	}
	defer resp.Body.Close()
	var snap engine.SessionSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatalf("decode /api/state: %v", err)
	}
	if snap.ReferenceLap == nil || snap.ReferenceLap.CarID != 1 {
		t.Fatalf("expected ReferenceLap for Car #1, got %+v", snap.ReferenceLap)
	}
	if len(snap.Cars) != 1 || !snap.Cars[0].HasDelta || math.Abs(snap.Cars[0].LiveDeltaMs-(-500.0)) > 20.0 {
		t.Fatalf("unexpected live delta in /api/state: %+v", snap.Cars)
	}

	// 2. Verify WebSocket connects, receives initial snapshot, and receives live frame broadcast.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("websocket dial error: %v", err)
	}
	defer conn.Close()

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, rawInit, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read initial WS message error: %v", err)
	}
	var env wsEnvelope
	if err := json.Unmarshal(rawInit, &env); err != nil {
		t.Fatalf("unmarshal WS snapshot envelope: %v", err)
	}
	if env.Type != "snapshot" {
		t.Fatalf("first WS message type = %q, want snapshot", env.Type)
	}

	frameBytes, err := marshalFrame("interlagos_ws", eng.ActiveCars())
	if err != nil {
		t.Fatalf("marshalFrame error: %v", err)
	}
	hub.Broadcast(frameBytes)

	_, rawFrame, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read broadcast frame error: %v", err)
	}
	var frameEnv wsEnvelope
	if err := json.Unmarshal(rawFrame, &frameEnv); err != nil {
		t.Fatalf("unmarshal broadcast frame: %v", err)
	}
	if frameEnv.Type != "frame" {
		t.Fatalf("broadcast message type = %q, want frame", frameEnv.Type)
	}
}
