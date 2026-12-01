package engine

import "github.com/pitwall/pitwall/internal/protocol"

const (
	// BucketSizeMeters is the spatial resolution (5m) for Reference Lap indexing (RF-07).
	BucketSizeMeters = 5.0
	// MaxTrackBuckets caps per-lap bucket arrays (up to 15 km circuit length).
	MaxTrackBuckets = 3000

	// Lap detection and validity thresholds.
	lapWrapDropMeters     = 500.0  // distance drop indicating start/finish crossing
	lapWrapNearZeroMeters = 300.0  // max distance after wrap to treat as start/finish line
	minValidLapStartDistM = 300.0  // lap must start near the line to qualify as Reference Lap
	minValidLapDistanceM  = 1500.0 // minimum circuit length to accept as valid timed lap
	minValidLapTimeMs     = 25_000 // minimum plausible lap time (25s)
	maxValidLapTimeMs     = 300_000
)

// DistanceBucket holds telemetry channels discretized at a 5-meter track bucket (RF-07 / RF-11).
type DistanceBucket struct {
	DistanceM float32 `json:"distance_m"`
	ElapsedMs float64 `json:"elapsed_ms"`
	SpeedKmh  float32 `json:"speed_kmh"`
	Throttle  uint8   `json:"throttle"`
	Brake     uint8   `json:"brake"`
	Gear      int8    `json:"gear"`
	RPM       uint16  `json:"rpm"`
	PosX      float32 `json:"pos_x"`
	PosY      float32 `json:"pos_y"`
	Populated bool    `json:"-"`
}

// TrackPoint represents a single 2D coordinate on the circuit outline (RF-10).
type TrackPoint struct {
	DistanceM float32 `json:"distance_m"`
	PosX      float32 `json:"pos_x"`
	PosY      float32 `json:"pos_y"`
}

// ReferenceLap stores a complete lap discretized in 5m buckets in memory (RF-07).
type ReferenceLap struct {
	SessionID   string           `json:"session_id"`
	CarID       uint16           `json:"car_id"`
	LapNumber   uint16           `json:"lap_number"`
	LapTimeMs   float64          `json:"lap_time_ms"`
	MaxDistM    float32          `json:"max_distance_m"`
	Sector1Ms   float64          `json:"sector1_ms"`
	Sector2Ms   float64          `json:"sector2_ms"`
	Sector3Ms   float64          `json:"sector3_ms"`
	Buckets     []DistanceBucket `json:"buckets"`
	BucketCount int              `json:"bucket_count"`
}

// InterpolateElapsedMs linearly interpolates the reference elapsed time at distanceM (RF-08).
func (r *ReferenceLap) InterpolateElapsedMs(distanceM float32) (float64, bool) {
	if r == nil || len(r.Buckets) == 0 || distanceM < 0 {
		return 0, false
	}

	idx := int(distanceM / BucketSizeMeters)
	if idx >= len(r.Buckets) {
		idx = len(r.Buckets) - 1
	}

	// Exact hit or clamp at start.
	if distanceM == 0 && r.Buckets[0].Populated {
		return r.Buckets[0].ElapsedMs, true
	}

	// Find lower populated bucket whose actual DistanceM <= distanceM.
	lo := idx
	for lo >= 0 && (!r.Buckets[lo].Populated || r.Buckets[lo].DistanceM > distanceM) {
		lo--
	}

	// Find upper populated bucket strictly after lo.
	hi := lo + 1
	if lo < 0 {
		hi = 0
	}
	for hi < len(r.Buckets) && !r.Buckets[hi].Populated {
		hi++
	}

	if lo < 0 && hi >= len(r.Buckets) {
		return 0, false
	}
	if lo < 0 {
		return r.Buckets[hi].ElapsedMs, true
	}
	if hi >= len(r.Buckets) {
		return r.Buckets[lo].ElapsedMs, true
	}

	dLo := float64(r.Buckets[lo].DistanceM)
	dHi := float64(r.Buckets[hi].DistanceM)
	d := float64(distanceM)

	if d <= dLo {
		return r.Buckets[lo].ElapsedMs, true
	}
	if d >= dHi || dHi <= dLo {
		return r.Buckets[hi].ElapsedMs, true
	}

	ratio := (d - dLo) / (dHi - dLo)
	return r.Buckets[lo].ElapsedMs + ratio*(r.Buckets[hi].ElapsedMs-r.Buckets[lo].ElapsedMs), true
}

// CompactBuckets returns only populated buckets sorted by distance for JSON API / UI charts.
func (r *ReferenceLap) CompactBuckets() []DistanceBucket {
	if r == nil {
		return nil
	}
	out := make([]DistanceBucket, 0, r.BucketCount)
	for i := range r.Buckets {
		if r.Buckets[i].Populated {
			out = append(out, r.Buckets[i])
		}
	}
	return out
}

// LapCompletedEvent is emitted whenever a car crosses the start/finish line (RF-06).
type LapCompletedEvent struct {
	SessionID      string  `json:"session_id"`
	CarID          uint16  `json:"car_id"`
	LapNumber      uint16  `json:"lap_number"`
	LapTimeMs      float64 `json:"lap_time_ms"`
	Sector1Ms      float64 `json:"sector1_ms"`
	Sector2Ms      float64 `json:"sector2_ms"`
	Sector3Ms      float64 `json:"sector3_ms"`
	MaxDistanceM   float32 `json:"max_distance_m"`
	Valid          bool    `json:"valid"`
	IsPersonalBest bool    `json:"is_personal_best"`
	IsSessionBest  bool    `json:"is_session_best"`
}

// CarTelemetryState is the live per-car telemetry payload sent to Pit Wall UI at ~20Hz.
type CarTelemetryState struct {
	CarID              uint16  `json:"car_id"`
	SessionTimestampMs uint64  `json:"session_timestamp_ms"`
	LapNumber          uint16  `json:"lap_number"`
	LapDistanceMeters  float32 `json:"lap_distance_meters"`
	LapElapsedMs       float64 `json:"lap_elapsed_ms"`
	SpeedKmh           float32 `json:"speed_kmh"`
	RPM                uint16  `json:"rpm"`
	Gear               int8    `json:"gear"`
	Throttle           uint8   `json:"throttle"`
	Brake              uint8   `json:"brake"`
	DRS                bool    `json:"drs"`
	InPitLane          bool    `json:"in_pit_lane"`
	SteeringAngle      float32 `json:"steering_angle"`
	TireTempFL         float32 `json:"tire_temp_fl"`
	TireTempFR         float32 `json:"tire_temp_fr"`
	TireTempRL         float32 `json:"tire_temp_rl"`
	TireTempRR         float32 `json:"tire_temp_rr"`
	PosX               float32 `json:"pos_x"`
	PosY               float32 `json:"pos_y"`
	LiveDeltaMs        float64 `json:"live_delta_ms"`
	PersonalDeltaMs    float64 `json:"personal_delta_ms"`
	HasDelta           bool    `json:"has_delta"`
	HasPersonalDelta   bool    `json:"has_personal_delta"`
	LastLapMs          float64 `json:"last_lap_ms"`
	BestLapMs          float64 `json:"best_lap_ms"`
	CompletedLaps      int     `json:"completed_laps"`
}

// ProcessResult holds events triggered by processing a single TelemetryPacket.
type ProcessResult struct {
	State               CarTelemetryState
	LapCompleted        *LapCompletedEvent
	NewSessionReference *ReferenceLap
}

// ReferenceLapSummary provides lightweight metadata for API snapshots.
type ReferenceLapSummary struct {
	SessionID   string  `json:"session_id"`
	CarID       uint16  `json:"car_id"`
	LapNumber   uint16  `json:"lap_number"`
	LapTimeMs   float64 `json:"lap_time_ms"`
	MaxDistM    float32 `json:"max_distance_m"`
	Sector1Ms   float64 `json:"sector1_ms"`
	Sector2Ms   float64 `json:"sector2_ms"`
	Sector3Ms   float64 `json:"sector3_ms"`
	BucketCount int     `json:"bucket_count"`
}

// SessionSnapshot captures the complete live state of a session for newly connected UI clients.
type SessionSnapshot struct {
	SessionID       string               `json:"session_id"`
	ActiveCars      int                  `json:"active_cars"`
	TotalLaps       int                  `json:"total_laps_completed"`
	TrackLengthM    float32              `json:"track_length_m"`
	TrackOutline    []TrackPoint         `json:"track_outline"`
	ReferenceLap    *ReferenceLapSummary `json:"reference_lap,omitempty"`
	ReferenceTrace  []DistanceBucket     `json:"reference_trace,omitempty"`
	Cars            []CarTelemetryState  `json:"cars"`
	RecentLaps      []LapCompletedEvent  `json:"recent_laps"`
}

// Helper to build a CarTelemetryState from a raw packet.
func stateFromPacket(pkt protocol.TelemetryPacket) CarTelemetryState {
	return CarTelemetryState{
		CarID:              pkt.CarID,
		SessionTimestampMs: pkt.SessionTimestampMs,
		LapNumber:          pkt.LapNumber,
		LapDistanceMeters:  pkt.LapDistanceMeters,
		SpeedKmh:           pkt.SpeedKmh,
		RPM:                pkt.RPM,
		Gear:               pkt.Gear,
		Throttle:           pkt.Throttle,
		Brake:              pkt.Brake,
		DRS:                (pkt.Flags & protocol.FlagDRSActive) != 0,
		InPitLane:          (pkt.Flags & protocol.FlagInPitLane) != 0,
		SteeringAngle:      pkt.SteeringAngle,
		TireTempFL:         pkt.TireTempFL,
		TireTempFR:         pkt.TireTempFR,
		TireTempRL:         pkt.TireTempRL,
		TireTempRR:         pkt.TireTempRR,
		PosX:               pkt.PosX,
		PosY:               pkt.PosY,
	}
}
