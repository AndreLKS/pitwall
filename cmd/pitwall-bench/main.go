package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pitwall/pitwall/internal/protocol"
)

type wsFrame struct {
	Type       string `json:"type"`
	ServerTsMs int64  `json:"server_ts_ms"`
	Data       struct {
		Cars []struct {
			CarID              uint16  `json:"car_id"`
			SessionTimestampMs uint64  `json:"session_timestamp_ms"`
			LapNumber          uint16  `json:"lap_number"`
			LapDistanceMeters  float32 `json:"lap_distance_meters"`
			SpeedKmh           float32 `json:"speed_kmh"`
			LiveDeltaMs        float64 `json:"live_delta_ms"`
			HasDelta           bool    `json:"has_delta"`
		} `json:"cars"`
	} `json:"data"`
}

// sendTracker records exact monotonic send timestamps keyed by (carID, sessionTimestampMs)
// so end-to-end UDP-to-WebSocket latency is measured on a single host clock with zero clock skew.
type sendTracker struct {
	mu      sync.Mutex
	records map[uint64]time.Time
}

func newSendTracker() *sendTracker {
	return &sendTracker{records: make(map[uint64]time.Time, 65536)}
}

func packKey(carID uint16, tsMs uint64) uint64 {
	return (uint64(carID) << 48) | (tsMs & 0x0000FFFFFFFFFFFF)
}

func (s *sendTracker) Record(carID uint16, tsMs uint64, at time.Time) {
	s.mu.Lock()
	s.records[packKey(carID, tsMs)] = at
	s.mu.Unlock()
}

func (s *sendTracker) Consume(carID uint16, tsMs uint64) (time.Time, bool) {
	k := packKey(carID, tsMs)
	s.mu.Lock()
	at, ok := s.records[k]
	if ok {
		delete(s.records, k)
	}
	s.mu.Unlock()
	return at, ok
}

func scrapeMetric(url, metricName string) float64 {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return -1
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return -1
	}
	for _, line := range strings.Split(string(body), "\n") {
		if strings.HasPrefix(line, metricName+" ") {
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				if v, err := strconv.ParseFloat(parts[1], 64); err == nil {
					return v
				}
			}
		}
	}
	return -1
}

func scrapeDroppedSum(url string) float64 {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return -1
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return -1
	}
	var total float64
	found := false
	for _, line := range strings.Split(string(body), "\n") {
		if strings.HasPrefix(line, "pitwall_udp_packets_dropped_total{") {
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				if v, err := strconv.ParseFloat(parts[1], 64); err == nil {
					total += v
					found = true
				}
			}
		}
	}
	if !found {
		return -1
	}
	return total
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil((p/100.0)*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func main() {
	var (
		udpTarget      = flag.String("udp-target", "127.0.0.1:20777", "UDP ingestor address")
		wsURL          = flag.String("ws-url", "ws://127.0.0.1:8080/ws", "Track Engine / UI WebSocket URL")
		ingestorMetric = flag.String("ingestor-metrics", "http://127.0.0.1:9101/metrics", "udp-ingestor Prometheus metrics URL")
		engineMetric   = flag.String("engine-metrics", "http://127.0.0.1:9102/metrics", "track-engine Prometheus metrics URL")
		coldMetric     = flag.String("cold-metrics", "http://127.0.0.1:9103/metrics", "cold-writer Prometheus metrics URL")
		cars           = flag.Int("cars", 20, "Number of simultaneous cars")
		hz             = flag.Int("hz", 100, "Per-car telemetry frequency in Hz (20 cars * 100Hz = 2,000 pkt/s)")
		duration       = flag.Duration("duration", 20*time.Second, "Sustained load test duration")
		warmup         = flag.Duration("warmup", 2*time.Second, "Warmup period excluded from latency percentiles")
	)
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	targetRate := (*cars) * (*hz)
	fmt.Printf("=== PitWall End-to-End Hot Path Benchmark ===\n")
	fmt.Printf("Target load:   %d cars x %d Hz = %d pkt/s for %s (warmup %s)\n", *cars, *hz, targetRate, *duration, *warmup)
	fmt.Printf("UDP target:    %s\n", *udpTarget)
	fmt.Printf("WebSocket URL: %s\n\n", *wsURL)

	// Baseline Prometheus counters before load test.
	preUdpRecv := scrapeMetric(*ingestorMetric, "pitwall_udp_packets_received_total")
	preUdpPub := scrapeMetric(*ingestorMetric, "pitwall_udp_packets_published_total")
	preUdpDrop := scrapeDroppedSum(*ingestorMetric)
	preEngProc := scrapeMetric(*engineMetric, "pitwall_engine_packets_processed_total")
	preColdWrit := scrapeMetric(*coldMetric, "pitwall_cold_packets_written_total")

	// Connect WebSocket listener on the same host clock.
	wsConn, _, err := websocket.DefaultDialer.Dial(*wsURL, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed connecting WebSocket %s: %v\n", *wsURL, err)
		os.Exit(1)
	}
	defer wsConn.Close()

	udpAddr, err := net.ResolveUDPAddr("udp", *udpTarget)
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve UDP addr: %v\n", err)
		os.Exit(1)
	}
	udpConn, err := net.DialUDP("udp", nil, udpAddr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "dial UDP: %v\n", err)
		os.Exit(1)
	}
	defer udpConn.Close()
	_ = udpConn.SetWriteBuffer(4 * 1024 * 1024)

	tracker := newSendTracker()
	var (
		latMu      sync.Mutex
		latMs      = make([]float64, 0, 16384)
		wsFrames   int
		benchStart = time.Now()
		measureAt  = benchStart.Add(*warmup)
		wsDone     = make(chan struct{})
	)

	// Dedicated WebSocket reader capturing exact host arrival timestamps.
	go func() {
		defer close(wsDone)
		for {
			_, raw, err := wsConn.ReadMessage()
			if err != nil {
				return
			}
			recvAt := time.Now()
			var frame wsFrame
			if err := json.Unmarshal(raw, &frame); err != nil || frame.Type != "frame" {
				continue
			}
			if recvAt.Before(measureAt) {
				continue
			}
			latMu.Lock()
			wsFrames++
			for _, c := range frame.Data.Cars {
				if sentAt, ok := tracker.Consume(c.CarID, c.SessionTimestampMs); ok {
					ms := float64(recvAt.Sub(sentAt).Microseconds()) / 1000.0
					if ms >= 0 && ms < 5000 {
						latMs = append(latMs, ms)
					}
				}
			}
			latMu.Unlock()
		}
	}()

	// Emit synthetic high-precision multi-car 100Hz bursts on an exact 10ms cadence (100Hz per car).
	// Use a unique SessionTimestampMs namespace (base = UnixMilli) so every packet is uniquely identifiable.
	baseTsMs := uint64(time.Now().UnixMilli())
	stepDur := time.Second / time.Duration(*hz) // 10ms at 100Hz
	totalTicks := int((*duration) / stepDur)

	var (
		buf         [protocol.PacketSize]byte
		packetsSent uint64
		writeErrors uint64
		sendStart   = time.Now()
	)

	for tick := 0; tick < totalTicks; tick++ {
		if ctx.Err() != nil {
			break
		}
		targetWall := sendStart.Add(time.Duration(tick) * stepDur)
		if wait := time.Until(targetWall); wait > 200*time.Microsecond {
			time.Sleep(wait)
		}

		// Unique timestamp per tick (stride 10ms at 100Hz).
		simTs := baseTsMs + uint64(tick)*uint64(1000/(*hz))
		frac := math.Mod(float64(tick)/float64(70*(*hz)), 1.0)
		lapNum := uint16(1 + tick/(70*(*hz)))
		distM := float32(frac * 4309.0)
		angle := frac * 2 * math.Pi

		for carIdx := 0; carIdx < *cars; carIdx++ {
			carID := uint16(101 + carIdx) // isolated benchmark car IDs (101..120)
			pkt := protocol.TelemetryPacket{
				SessionTimestampMs: simTs,
				CarID:              carID,
				LapNumber:          lapNum,
				LapDistanceMeters:  distM,
				SpeedKmh:           285.0 + float32(carIdx),
				RPM:                11400,
				Gear:               7,
				Throttle:           100,
				Brake:              0,
				Flags:              protocol.FlagDRSActive,
				Reserved:           [2]byte{protocol.ProtocolVersion, 0},
				SteeringAngle:      float32(0.15 * math.Sin(angle*4)),
				TireTempFL:         95.2,
				TireTempFR:         96.4,
				TireTempRL:         93.8,
				TireTempRR:         94.5,
				PosX:               float32(600 * math.Cos(angle)),
				PosY:               float32(400 * math.Sin(angle)),
			}
			pkt.EncodeArray(&buf)
			sentAt := time.Now()
			tracker.Record(carID, simTs, sentAt)
			if _, err := udpConn.Write(buf[:]); err != nil {
				writeErrors++
			} else {
				packetsSent++
			}
		}
	}

	elapsed := time.Since(sendStart)
	// Allow trailing WS frames and QuestDB final batch (250ms flush) to settle.
	time.Sleep(600 * time.Millisecond)
	_ = wsConn.Close()
	<-wsDone

	postUdpRecv := scrapeMetric(*ingestorMetric, "pitwall_udp_packets_received_total")
	postUdpPub := scrapeMetric(*ingestorMetric, "pitwall_udp_packets_published_total")
	postUdpDrop := scrapeDroppedSum(*ingestorMetric)
	postEngProc := scrapeMetric(*engineMetric, "pitwall_engine_packets_processed_total")
	postColdWrit := scrapeMetric(*coldMetric, "pitwall_cold_packets_written_total")

	deltaUdpRecv := postUdpRecv - preUdpRecv
	deltaUdpPub := postUdpPub - preUdpPub
	deltaUdpDrop := postUdpDrop - preUdpDrop
	deltaEngProc := postEngProc - preEngProc
	deltaColdWrit := postColdWrit - preColdWrit

	achievedRate := float64(packetsSent) / elapsed.Seconds()
	lossCount := float64(packetsSent) - deltaUdpRecv
	if lossCount < 0 {
		lossCount = 0
	}
	dropRatePct := ((lossCount + math.Max(0, deltaUdpDrop)) / float64(packetsSent)) * 100.0

	latMu.Lock()
	sort.Float64s(latMs)
	nSamples := len(latMs)
	var sumLat float64
	for _, v := range latMs {
		sumLat += v
	}
	avgLat := 0.0
	if nSamples > 0 {
		avgLat = sumLat / float64(nSamples)
	}
	minLat := percentile(latMs, 0)
	p50 := percentile(latMs, 50)
	p90 := percentile(latMs, 90)
	p95 := percentile(latMs, 95)
	p99 := percentile(latMs, 99)
	maxLat := percentile(latMs, 100)
	latMu.Unlock()

	rnf01Pass := nSamples > 0 && p99 < 50.0
	rnf02Pass := achievedRate >= 2000.0 && dropRatePct < 0.1

	fmt.Printf("=== Throughput & Delivery Parity ===\n")
	fmt.Printf("Elapsed:               %s\n", elapsed.Round(time.Millisecond))
	fmt.Printf("Packets Sent (UDP):    %d (%.1f pkt/s, write errors: %d)\n", packetsSent, achievedRate, writeErrors)
	fmt.Printf("Ingestor Received:     %.0f\n", deltaUdpRecv)
	fmt.Printf("NATS Published:        %.0f\n", deltaUdpPub)
	fmt.Printf("Ingestor Dropped:      %.0f (total loss rate: %.4f%%)\n", deltaUdpDrop, dropRatePct)
	fmt.Printf("Track Engine Processed:%.0f\n", deltaEngProc)
	fmt.Printf("QuestDB Cold Written:  %.0f\n", deltaColdWrit)
	fmt.Printf("\n=== End-to-End Hot Path Latency (UDP Send -> WebSocket Receive) ===\n")
	fmt.Printf("WS Frames Measured:    %d (~%.1f Hz)\n", wsFrames, float64(wsFrames)/((*duration)-(*warmup)).Seconds())
	fmt.Printf("Latency Samples:       %d\n", nSamples)
	fmt.Printf("Min:                   %.2f ms\n", minLat)
	fmt.Printf("Avg:                   %.2f ms\n", avgLat)
	fmt.Printf("p50:                   %.2f ms\n", p50)
	fmt.Printf("p90:                   %.2f ms\n", p90)
	fmt.Printf("p95:                   %.2f ms\n", p95)
	fmt.Printf("p99:                   %.2f ms  (Target RNF-01: < 50.00 ms)\n", p99)
	fmt.Printf("Max:                   %.2f ms\n", maxLat)
	fmt.Printf("\n=== Verdict ===\n")
	fmt.Printf("RNF-01 (p99 < 50ms):           %s\n", passStr(rnf01Pass))
	fmt.Printf("RNF-02 (>=2000 pkt/s, <0.1%%):  %s\n", passStr(rnf02Pass))

	if !rnf01Pass || !rnf02Pass {
		os.Exit(1)
	}
}

func passStr(ok bool) string {
	if ok {
		return "PASS"
	}
	return "FAIL"
}
