package engine

import (
	"sort"
	"sync"

	"github.com/pitwall/pitwall/internal/protocol"
)

type carTracker struct {
	carID              uint16
	initialized        bool
	currentLap         uint16
	lapStartTsMs       uint64
	lapStartDistM      float32
	prevDistM          float32
	prevTsMs           uint64
	maxDistM           float32
	maxBucketIdx       int
	currentBuckets     []DistanceBucket
	currentBucketCount int

	// Sector split elapsed times (ms from lap start) for the active lap.
	sector1Ms float64
	sector2Ms float64

	lastLapMs     float64
	completedLaps int
	personalBest  *ReferenceLap
	latest        CarTelemetryState
}

func newCarTracker(carID uint16) *carTracker {
	return &carTracker{
		carID:          carID,
		currentBuckets: make([]DistanceBucket, 1200), // pre-allocated for 6 km circuits (1200 * 5m)
	}
}

func (c *carTracker) resetLap(lapNum uint16, startTsMs uint64, startDistM float32) {
	c.currentLap = lapNum
	c.lapStartTsMs = startTsMs
	c.lapStartDistM = startDistM
	c.maxDistM = startDistM
	c.maxBucketIdx = -1
	c.currentBucketCount = 0
	c.sector1Ms = 0
	c.sector2Ms = 0
	clear(c.currentBuckets)
}

func (c *carTracker) recordBucket(pkt protocol.TelemetryPacket, elapsedMs float64) {
	if pkt.LapDistanceMeters < 0 {
		return
	}
	idx := int(pkt.LapDistanceMeters / BucketSizeMeters)
	if idx >= MaxTrackBuckets {
		return
	}
	if idx >= len(c.currentBuckets) {
		newCap := idx + 128
		if newCap > MaxTrackBuckets {
			newCap = MaxTrackBuckets
		}
		grown := make([]DistanceBucket, newCap)
		copy(grown, c.currentBuckets)
		c.currentBuckets = grown
	}

	b := &c.currentBuckets[idx]
	// Store the first sample entering each 5m bucket (closest to bucket boundary idx*5m)
	// or update if this sample is closer to the bucket nominal distance.
	nominalDist := float32(idx) * BucketSizeMeters
	if !b.Populated {
		c.currentBucketCount++
	} else {
		prevErr := absf32(b.DistanceM - nominalDist)
		currErr := absf32(pkt.LapDistanceMeters - nominalDist)
		if currErr > prevErr {
			return
		}
	}

	*b = DistanceBucket{
		DistanceM: pkt.LapDistanceMeters,
		ElapsedMs: elapsedMs,
		SpeedKmh:  pkt.SpeedKmh,
		Throttle:  pkt.Throttle,
		Brake:     pkt.Brake,
		Gear:      pkt.Gear,
		RPM:       pkt.RPM,
		PosX:      pkt.PosX,
		PosY:      pkt.PosY,
		Populated: true,
	}
	if idx > c.maxBucketIdx {
		c.maxBucketIdx = idx
	}
}

func (c *carTracker) snapshotReferenceLap(sessionID string, lapNum uint16, lapTimeMs, s1, s2, s3 float64) *ReferenceLap {
	size := c.maxBucketIdx + 1
	if size < 0 {
		size = 0
	}
	buckets := make([]DistanceBucket, size)
	copy(buckets, c.currentBuckets[:size])

	return &ReferenceLap{
		SessionID:   sessionID,
		CarID:       c.carID,
		LapNumber:   lapNum,
		LapTimeMs:   lapTimeMs,
		MaxDistM:    c.maxDistM,
		Sector1Ms:   s1,
		Sector2Ms:   s2,
		Sector3Ms:   s3,
		Buckets:     buckets,
		BucketCount: c.currentBucketCount,
	}
}

func (c *carTracker) compactCurrentLap() []DistanceBucket {
	if c.maxBucketIdx < 0 {
		return nil
	}
	out := make([]DistanceBucket, 0, c.currentBucketCount)
	limit := c.maxBucketIdx + 1
	if limit > len(c.currentBuckets) {
		limit = len(c.currentBuckets)
	}
	for i := 0; i < limit; i++ {
		if c.currentBuckets[i].Populated {
			out = append(out, c.currentBuckets[i])
		}
	}
	return out
}

// TrackEngine processes raw telemetry packets in memory, detecting laps/sectors,
// maintaining 5m-bucketed Reference Laps, and computing millisecond Live Delta Time (RF-06..RF-08).
type TrackEngine struct {
	mu           sync.RWMutex
	sessionID    string
	cars         map[uint16]*carTracker
	sessionBest  *ReferenceLap
	trackLengthM float32
	trackOutline []TrackPoint
	totalLaps    int
	recentLaps   []LapCompletedEvent
}

// NewTrackEngine initializes a TrackEngine for the given session.
func NewTrackEngine(sessionID string) *TrackEngine {
	return &TrackEngine{
		sessionID:  sessionID,
		cars:       make(map[uint16]*carTracker, 24),
		recentLaps: make([]LapCompletedEvent, 0, 64),
	}
}

// Process ingests a single high-frequency TelemetryPacket and returns updated car state
// plus any lap completion or new session Reference Lap events.
func (e *TrackEngine) Process(sessionID string, pkt protocol.TelemetryPacket) ProcessResult {
	e.mu.Lock()
	defer e.mu.Unlock()

	if sessionID != "" && e.sessionID == "" {
		e.sessionID = sessionID
	}
	activeSession := sessionID
	if activeSession == "" {
		activeSession = e.sessionID
	}

	car, ok := e.cars[pkt.CarID]
	if !ok {
		car = newCarTracker(pkt.CarID)
		e.cars[pkt.CarID] = car
	}

	var res ProcessResult

	if !car.initialized {
		car.initialized = true
		car.resetLap(pkt.LapNumber, pkt.SessionTimestampMs, pkt.LapDistanceMeters)
		car.prevDistM = pkt.LapDistanceMeters
		car.prevTsMs = pkt.SessionTimestampMs
	} else {
		// Detect start/finish line crossing (RF-06):
		//   1. Explicit LapNumber increment, OR
		//   2. Distance wrap from high track distance back near 0m.
		lapIncremented := pkt.LapNumber > car.currentLap
		distanceWrapped := (car.prevDistM - pkt.LapDistanceMeters) > lapWrapDropMeters &&
			pkt.LapDistanceMeters < lapWrapNearZeroMeters

		if lapIncremented || distanceWrapped {
			completedLapNum := car.currentLap
			var lapTimeMs float64
			if pkt.SessionTimestampMs >= car.lapStartTsMs {
				lapTimeMs = float64(pkt.SessionTimestampMs - car.lapStartTsMs)
			}

			s1 := car.sector1Ms
			s2 := car.sector2Ms
			var s3 float64
			if s1 > 0 && s2 > 0 && lapTimeMs > s1+s2 {
				s3 = lapTimeMs - s1 - s2
			}

			valid := car.lapStartDistM < minValidLapStartDistM &&
				car.maxDistM >= minValidLapDistanceM &&
				lapTimeMs >= minValidLapTimeMs &&
				lapTimeMs <= maxValidLapTimeMs &&
				car.currentBucketCount >= 100

			ev := &LapCompletedEvent{
				SessionID:    activeSession,
				CarID:        pkt.CarID,
				LapNumber:    completedLapNum,
				LapTimeMs:    lapTimeMs,
				Sector1Ms:    s1,
				Sector2Ms:    s2,
				Sector3Ms:    s3,
				MaxDistanceM: car.maxDistM,
				Valid:        valid,
			}

			if valid {
				car.lastLapMs = lapTimeMs
				car.completedLaps++
				e.totalLaps++

				if car.maxDistM > e.trackLengthM {
					e.trackLengthM = car.maxDistM
				}

				if car.personalBest == nil || lapTimeMs < car.personalBest.LapTimeMs {
					ev.IsPersonalBest = true
					car.personalBest = car.snapshotReferenceLap(activeSession, completedLapNum, lapTimeMs, s1, s2, s3)
				}

				if e.sessionBest == nil || lapTimeMs < e.sessionBest.LapTimeMs {
					ev.IsSessionBest = true
					if car.personalBest != nil && car.personalBest.LapNumber == completedLapNum {
						e.sessionBest = car.personalBest
					} else {
						e.sessionBest = car.snapshotReferenceLap(activeSession, completedLapNum, lapTimeMs, s1, s2, s3)
					}
					e.trackOutline = buildTrackOutline(e.sessionBest)
					res.NewSessionReference = e.sessionBest
				}

				e.recentLaps = append(e.recentLaps, *ev)
				if len(e.recentLaps) > 100 {
					e.recentLaps = e.recentLaps[len(e.recentLaps)-100:]
				}
			}

			res.LapCompleted = ev

			nextLap := pkt.LapNumber
			if nextLap <= completedLapNum {
				nextLap = completedLapNum + 1
			}
			car.resetLap(nextLap, pkt.SessionTimestampMs, pkt.LapDistanceMeters)
		}
	}

	// Update elapsed time & track progress in active lap.
	var elapsedMs float64
	if pkt.SessionTimestampMs >= car.lapStartTsMs {
		elapsedMs = float64(pkt.SessionTimestampMs - car.lapStartTsMs)
	}
	if pkt.LapDistanceMeters > car.maxDistM {
		car.maxDistM = pkt.LapDistanceMeters
	}

	// Sector split detection (1/3 and 2/3 of known track length, defaulting to 4309m Interlagos until calibrated).
	refTrackLen := e.trackLengthM
	if refTrackLen < minValidLapDistanceM {
		refTrackLen = 4309.0
	}
	if car.sector1Ms == 0 && pkt.LapDistanceMeters >= refTrackLen/3.0 {
		car.sector1Ms = elapsedMs
	}
	if car.sector2Ms == 0 && car.sector1Ms > 0 && pkt.LapDistanceMeters >= (2.0*refTrackLen)/3.0 {
		car.sector2Ms = elapsedMs - car.sector1Ms
	}

	car.recordBucket(pkt, elapsedMs)
	car.prevDistM = pkt.LapDistanceMeters
	car.prevTsMs = pkt.SessionTimestampMs

	// Compute Live Delta Time (RF-08): Delta(D) = T_atual(D) - T_ref(D).
	state := stateFromPacket(pkt)
	state.LapNumber = car.currentLap
	state.LapElapsedMs = elapsedMs
	state.LastLapMs = car.lastLapMs
	state.CompletedLaps = car.completedLaps
	if car.personalBest != nil {
		state.BestLapMs = car.personalBest.LapTimeMs
		if refMs, ok := car.personalBest.InterpolateElapsedMs(pkt.LapDistanceMeters); ok {
			state.PersonalDeltaMs = elapsedMs - refMs
			state.HasPersonalDelta = true
		}
	}
	if e.sessionBest != nil {
		if refMs, ok := e.sessionBest.InterpolateElapsedMs(pkt.LapDistanceMeters); ok {
			state.LiveDeltaMs = elapsedMs - refMs
			state.HasDelta = true
		}
	} else if state.HasPersonalDelta {
		state.LiveDeltaMs = state.PersonalDeltaMs
		state.HasDelta = true
	}

	car.latest = state
	res.State = state
	return res
}

// ActiveCars returns the latest state of all tracked cars sorted by CarID.
func (e *TrackEngine) ActiveCars() []CarTelemetryState {
	e.mu.RLock()
	defer e.mu.RUnlock()

	cars := make([]CarTelemetryState, 0, len(e.cars))
	for _, c := range e.cars {
		cars = append(cars, c.latest)
	}
	sort.Slice(cars, func(i, j int) bool {
		return cars[i].CarID < cars[j].CarID
	})
	return cars
}

// Snapshot returns a full session snapshot for REST or newly joined WebSocket clients.
func (e *TrackEngine) Snapshot() SessionSnapshot {
	e.mu.RLock()
	defer e.mu.RUnlock()

	cars := make([]CarTelemetryState, 0, len(e.cars))
	for _, c := range e.cars {
		cars = append(cars, c.latest)
	}
	sort.Slice(cars, func(i, j int) bool {
		return cars[i].CarID < cars[j].CarID
	})

	recent := make([]LapCompletedEvent, len(e.recentLaps))
	copy(recent, e.recentLaps)

	outline := make([]TrackPoint, len(e.trackOutline))
	copy(outline, e.trackOutline)

	snap := SessionSnapshot{
		SessionID:    e.sessionID,
		ActiveCars:   len(cars),
		TotalLaps:    e.totalLaps,
		TrackLengthM: e.trackLengthM,
		TrackOutline: outline,
		Cars:         cars,
		RecentLaps:   recent,
	}

	if e.sessionBest != nil {
		snap.ReferenceLap = &ReferenceLapSummary{
			SessionID:   e.sessionBest.SessionID,
			CarID:       e.sessionBest.CarID,
			LapNumber:   e.sessionBest.LapNumber,
			LapTimeMs:   e.sessionBest.LapTimeMs,
			MaxDistM:    e.sessionBest.MaxDistM,
			Sector1Ms:   e.sessionBest.Sector1Ms,
			Sector2Ms:   e.sessionBest.Sector2Ms,
			Sector3Ms:   e.sessionBest.Sector3Ms,
			BucketCount: e.sessionBest.BucketCount,
		}
		snap.ReferenceTrace = e.sessionBest.CompactBuckets()
	}

	return snap
}

// ReferenceLap returns the current session fastest ReferenceLap (or nil if none recorded yet).
func (e *TrackEngine) ReferenceLap() *ReferenceLap {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.sessionBest
}

// CarCurrentLapTrace returns the active lap 5m buckets for a specific car (for RF-11 live overlay).
func (e *TrackEngine) CarCurrentLapTrace(carID uint16) ([]DistanceBucket, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	car, ok := e.cars[carID]
	if !ok {
		return nil, false
	}
	return car.compactCurrentLap(), true
}

func buildTrackOutline(ref *ReferenceLap) []TrackPoint {
	if ref == nil {
		return nil
	}
	// Sample every 2 buckets (10m) for a crisp, lightweight 2D track polyline (~430 pts for Interlagos).
	pts := make([]TrackPoint, 0, ref.BucketCount/2+1)
	for i := 0; i < len(ref.Buckets); i += 2 {
		b := ref.Buckets[i]
		if !b.Populated {
			continue
		}
		if b.PosX == 0 && b.PosY == 0 {
			continue
		}
		pts = append(pts, TrackPoint{
			DistanceM: b.DistanceM,
			PosX:      b.PosX,
			PosY:      b.PosY,
		})
	}
	return pts
}

func absf32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}
