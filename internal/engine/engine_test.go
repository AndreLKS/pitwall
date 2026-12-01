package engine

import (
	"math"
	"testing"

	"github.com/pitwall/pitwall/internal/protocol"
)

// simulateLap feeds synthetic 60Hz telemetry over a 4300m lap at constant speed
// so exact analytical elapsed times and deltas can be verified to millisecond precision.
func simulateLap(eng *TrackEngine, carID, lapNum uint16, startTsMs uint64, lapTimeMs float64, trackLenM float64) ProcessResult {
	const hz = 60.0
	steps := int(math.Round((lapTimeMs / 1000.0) * hz))
	var lastRes ProcessResult
	for i := 0; i < steps; i++ {
		frac := float64(i) / float64(steps)
		ts := startTsMs + uint64(math.Round(frac*lapTimeMs))
		dist := float32(frac * trackLenM)
		angle := frac * 2 * math.Pi
		pkt := protocol.TelemetryPacket{
			SessionTimestampMs: ts,
			CarID:              carID,
			LapNumber:          lapNum,
			LapDistanceMeters:  dist,
			SpeedKmh:           float32((trackLenM / (lapTimeMs / 1000.0)) * 3.6),
			RPM:                11500,
			Gear:               7,
			Throttle:           100,
			Brake:              0,
			PosX:               float32(500 * math.Cos(angle)),
			PosY:               float32(500 * math.Sin(angle)),
		}
		lastRes = eng.Process("interlagos_test", pkt)
	}
	return lastRes
}

func TestLapDetectionReferenceLapAndLiveDelta(t *testing.T) {
	eng := NewTrackEngine("interlagos_test")

	const trackLen = 4300.0
	const lap1TimeMs = 72_000.0 // 1:12.000 reference lap
	const lap2TimeMs = 70_000.0 // 1:10.000 (-2000ms faster overall -> -1000ms at midpoint!)

	// Complete Lap 1 for Car #1.
	simulateLap(eng, 1, 1, 0, lap1TimeMs, trackLen)

	// Cross start/finish line into Lap 2 at exact t=72,000ms.
	crossRes := eng.Process("interlagos_test", protocol.TelemetryPacket{
		SessionTimestampMs: uint64(lap1TimeMs),
		CarID:              1,
		LapNumber:          2,
		LapDistanceMeters:  0,
		SpeedKmh:           310,
		Gear:               8,
		Throttle:           100,
	})

	if crossRes.LapCompleted == nil {
		t.Fatalf("expected LapCompletedEvent when crossing start/finish line")
	}
	if !crossRes.LapCompleted.Valid || !crossRes.LapCompleted.IsSessionBest || !crossRes.LapCompleted.IsPersonalBest {
		t.Fatalf("expected valid session+personal best lap, got %+v", crossRes.LapCompleted)
	}
	if math.Abs(crossRes.LapCompleted.LapTimeMs-lap1TimeMs) > 1.0 {
		t.Fatalf("LapTimeMs = %.2f, want %.2f", crossRes.LapCompleted.LapTimeMs, lap1TimeMs)
	}
	if crossRes.NewSessionReference == nil {
		t.Fatalf("expected NewSessionReference to be populated")
	}
	if crossRes.NewSessionReference.BucketCount < 850 {
		t.Fatalf("expected ~860 5m buckets for 4300m track, got %d", crossRes.NewSessionReference.BucketCount)
	}

	// Verify sectors sum to full lap time.
	sectorSum := crossRes.LapCompleted.Sector1Ms + crossRes.LapCompleted.Sector2Ms + crossRes.LapCompleted.Sector3Ms
	if math.Abs(sectorSum-lap1TimeMs) > 1.0 {
		t.Fatalf("sector sum %.2f != lap time %.2f", sectorSum, lap1TimeMs)
	}

	// Now check Live Delta Time halfway through Lap 2 (D = 2150m):
	// Reference lap takes 36,000ms to reach 2150m; Lap 2 reaches 2150m in 35,000ms -> Delta = -1000ms (faster/green).
	midRes := eng.Process("interlagos_test", protocol.TelemetryPacket{
		SessionTimestampMs: uint64(lap1TimeMs) + 35_000,
		CarID:              1,
		LapNumber:          2,
		LapDistanceMeters:  2150.0,
		SpeedKmh:           315,
		Gear:               8,
		Throttle:           100,
	})

	if !midRes.State.HasDelta || !midRes.State.HasPersonalDelta {
		t.Fatalf("expected HasDelta and HasPersonalDelta to be true after Reference Lap is set")
	}
	if math.Abs(midRes.State.LiveDeltaMs-(-1000.0)) > 20.0 {
		t.Fatalf("LiveDeltaMs at 2150m = %.2f ms, want ~ -1000.0 ms", midRes.State.LiveDeltaMs)
	}

	// Verify a slower car (Car #44, 74,000ms pace -> 37,000ms at 2150m) gets positive delta (~ +1000ms / red).
	eng.Process("interlagos_test", protocol.TelemetryPacket{
		SessionTimestampMs: 0,
		CarID:              44,
		LapNumber:          1,
		LapDistanceMeters:  0,
	})
	slowRes := eng.Process("interlagos_test", protocol.TelemetryPacket{
		SessionTimestampMs: 37_000,
		CarID:              44,
		LapNumber:          1,
		LapDistanceMeters:  2150.0,
	})
	if !slowRes.State.HasDelta {
		t.Fatalf("expected Car #44 to compute LiveDelta against Session Reference Lap")
	}
	if math.Abs(slowRes.State.LiveDeltaMs-1000.0) > 20.0 {
		t.Fatalf("Car #44 LiveDeltaMs at 2150m = %.2f ms, want ~ +1000.0 ms", slowRes.State.LiveDeltaMs)
	}

	// Verify Car #1 completing faster Lap 2 updates Session Reference Lap.
	simulateLap(eng, 1, 2, uint64(lap1TimeMs), lap2TimeMs, trackLen)
	crossRes2 := eng.Process("interlagos_test", protocol.TelemetryPacket{
		SessionTimestampMs: uint64(lap1TimeMs + lap2TimeMs),
		CarID:              1,
		LapNumber:          3,
		LapDistanceMeters:  0,
	})
	if crossRes2.NewSessionReference == nil || math.Abs(crossRes2.NewSessionReference.LapTimeMs-lap2TimeMs) > 1.0 {
		t.Fatalf("expected Session Reference Lap updated to 70,000ms, got %+v", crossRes2.NewSessionReference)
	}
}

func TestDistanceWrapDetectionWithoutLapNumberIncrement(t *testing.T) {
	eng := NewTrackEngine("wrap_test")
	simulateLap(eng, 16, 1, 0, 71_000, 4300.0)

	// Some simulators reset distance to ~0 before incrementing LapNumber.
	res := eng.Process("wrap_test", protocol.TelemetryPacket{
		SessionTimestampMs: 71_000,
		CarID:              16,
		LapNumber:          1, // intentionally unchanged
		LapDistanceMeters:  4.5,
	})
	if res.LapCompleted == nil || !res.LapCompleted.Valid {
		t.Fatalf("expected distance-wrap lap completion detection, got %+v", res.LapCompleted)
	}
	if res.State.LapNumber != 2 {
		t.Fatalf("expected internal LapNumber incremented to 2, got %d", res.State.LapNumber)
	}
}

func TestInterpolateBetweenNonAdjacentBuckets(t *testing.T) {
	ref := &ReferenceLap{
		Buckets: make([]DistanceBucket, 20),
	}
	ref.Buckets[2] = DistanceBucket{DistanceM: 10.0, ElapsedMs: 100.0, Populated: true}
	ref.Buckets[6] = DistanceBucket{DistanceM: 30.0, ElapsedMs: 300.0, Populated: true}

	got, ok := ref.InterpolateElapsedMs(20.0)
	if !ok {
		t.Fatal("expected interpolation ok")
	}
	if math.Abs(got-200.0) > 1e-6 {
		t.Fatalf("InterpolateElapsedMs(20.0) = %f, want 200.0", got)
	}
}
