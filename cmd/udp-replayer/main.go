package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/pitwall/pitwall/internal/protocol"
)

type ReplayConfig struct {
	Target   string
	Hz       float64
	Speed    float64
	Rate     float64
	Loop     bool
	Duration time.Duration
}

type ReplayResult struct {
	PacketsSent uint64
	WriteErrors uint64
	Elapsed     time.Duration
}

func runReplay(ctx context.Context, packets []protocol.TelemetryPacket, stats LoadStats, cfg ReplayConfig, logger *slog.Logger) (ReplayResult, error) {
	udpAddr, err := net.ResolveUDPAddr("udp", cfg.Target)
	if err != nil {
		return ReplayResult{}, fmt.Errorf("resolve target %q: %w", cfg.Target, err)
	}
	conn, err := net.DialUDP("udp", nil, udpAddr)
	if err != nil {
		return ReplayResult{}, fmt.Errorf("dial udp %q: %w", cfg.Target, err)
	}
	defer conn.Close()
	_ = conn.SetWriteBuffer(4 * 1024 * 1024)

	if cfg.Duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cfg.Duration)
		defer cancel()
	}

	speed := cfg.Speed
	if speed <= 0 {
		speed = 1.0
	}
	if cfg.Hz > 0 && stats.InferredHz > 0 {
		speed *= cfg.Hz / stats.InferredHz
	}

	// Determine lap span per dataset pass so --loop increments laps cleanly.
	var maxLap uint16
	for i := range packets {
		if packets[i].LapNumber > maxLap {
			maxLap = packets[i].LapNumber
		}
	}
	if maxLap == 0 {
		maxLap = 1
	}

	var (
		buf         [protocol.PacketSize]byte
		startWall   = time.Now()
		lastReport  = startWall
		lastSent    uint64
		sent        uint64
		writeErrors uint64
		loopCount   uint64
	)

	logger.Info(
		"starting UDP telemetry replay",
		"target", cfg.Target,
		"packets", stats.TotalPackets,
		"cars", stats.UniqueCars,
		"dataset_hz", fmt.Sprintf("%.1f", stats.InferredHz),
		"speed", fmt.Sprintf("%.2fx", speed),
		"fixed_rate_pps", cfg.Rate,
		"loop", cfg.Loop,
	)

	for {
		passStartWall := time.Now()
		tsOffsetMs := loopCount * (stats.DurationMs + 17)
		lapOffset := uint16(loopCount) * maxLap

		for i := range packets {
			if ctx.Err() != nil {
				return ReplayResult{PacketsSent: sent, WriteErrors: writeErrors, Elapsed: time.Since(startWall)}, nil
			}

			// Pace according to fixed aggregate rate OR dataset SessionTimestampMs.
			var targetWall time.Time
			if cfg.Rate > 0 {
				expected := time.Duration(float64(sent) / cfg.Rate * float64(time.Second))
				targetWall = startWall.Add(expected)
			} else {
				simDur := time.Duration(float64(packets[i].SessionTimestampMs)/speed) * time.Millisecond
				targetWall = passStartWall.Add(simDur)
			}

			if wait := time.Until(targetWall); wait > 500*time.Microsecond {
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ReplayResult{PacketsSent: sent, WriteErrors: writeErrors, Elapsed: time.Since(startWall)}, nil
				case <-timer.C:
				}
			}

			pkt := packets[i]
			if loopCount > 0 {
				pkt.SessionTimestampMs += tsOffsetMs
				pkt.LapNumber += lapOffset
			}
			pkt.EncodeArray(&buf)

			if _, err := conn.Write(buf[:]); err != nil {
				writeErrors++
			} else {
				sent++
			}

			if now := time.Now(); now.Sub(lastReport) >= 2*time.Second {
				deltaPkts := sent - lastSent
				rate := float64(deltaPkts) / now.Sub(lastReport).Seconds()
				logger.Info(
					"replay progress",
					"sent", sent,
					"rate_pps", fmt.Sprintf("%.1f", rate),
					"errors", writeErrors,
					"sim_ms", pkt.SessionTimestampMs,
				)
				lastReport = now
				lastSent = sent
			}
		}

		if !cfg.Loop {
			break
		}
		loopCount++
	}

	return ReplayResult{
		PacketsSent: sent,
		WriteErrors: writeErrors,
		Elapsed:     time.Since(startWall),
	}, nil
}

func main() {
	var (
		filePath = flag.String("file", "", "Path to FastF1 exported telemetry dataset (.csv or .parquet)")
		target   = flag.String("target", "127.0.0.1:20777", "Destination UDP ingestor host:port")
		cars     = flag.Int("cars", 0, "Maximum number of simultaneous cars to replay (0 = all in file)")
		hz       = flag.Float64("hz", 0, "Target per-car replay frequency in Hz (0 = native dataset cadence)")
		speed    = flag.Float64("speed", 1.0, "Replay speed multiplier (1.0 = realtime)")
		rate     = flag.Float64("rate", 0, "Optional fixed aggregate packet rate in packets/sec (overrides timestamps for load testing)")
		loop     = flag.Bool("loop", false, "Loop dataset continuously")
		duration = flag.Duration("duration", 0, "Optional maximum replay duration (e.g. 15s, 2m)")
	)
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	if *filePath == "" {
		logger.Error("--file is required (path to .csv or .parquet exported by scripts/fetch_f1_session.py)")
		os.Exit(1)
	}

	loadStart := time.Now()
	packets, stats, err := LoadPackets(*filePath, *cars)
	if err != nil {
		logger.Error("failed to load telemetry dataset", "file", *filePath, "err", err)
		os.Exit(1)
	}
	logger.Info(
		"loaded telemetry dataset",
		"file", *filePath,
		"packets", stats.TotalPackets,
		"cars", stats.UniqueCars,
		"duration_s", fmt.Sprintf("%.1f", float64(stats.DurationMs)/1000.0),
		"inferred_hz", fmt.Sprintf("%.1f", stats.InferredHz),
		"load_time", time.Since(loadStart).Round(time.Millisecond),
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res, err := runReplay(ctx, packets, stats, ReplayConfig{
		Target:   *target,
		Hz:       *hz,
		Speed:    *speed,
		Rate:     *rate,
		Loop:     *loop,
		Duration: *duration,
	}, logger)
	if err != nil {
		logger.Error("replay failed", "err", err)
		os.Exit(1)
	}

	avgRate := 0.0
	if res.Elapsed > 0 {
		avgRate = float64(res.PacketsSent) / res.Elapsed.Seconds()
	}
	logger.Info(
		"replay finished",
		"packets_sent", res.PacketsSent,
		"write_errors", res.WriteErrors,
		"elapsed", res.Elapsed.Round(time.Millisecond),
		"avg_rate_pps", fmt.Sprintf("%.1f", avgRate),
	)
}
