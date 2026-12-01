package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"
	"github.com/pitwall/pitwall/internal/protocol"
)

func TestLoadCSVAndParquet(t *testing.T) {
	tmp := t.TempDir()

	csvPath := filepath.Join(tmp, "sample.csv")
	csvContent := "session_timestamp_ms,car_id,lap_number,lap_distance_meters,speed_kmh,rpm,gear,throttle,brake,flags,steering_angle,tire_temp_fl,tire_temp_fr,tire_temp_rl,tire_temp_rr,pos_x,pos_y\n" +
		"100,1,1,10.5,250.2,11000,6,100,0,32,-0.12,95.1,96.2,93.0,94.0,100.5,-50.2\n" +
		"100,44,1,8.0,248.0,10900,6,98,0,0,-0.10,94.0,95.0,92.0,93.0,98.0,-49.0\n" +
		"117,1,1,11.6,252.0,11100,6,100,0,32,-0.11,95.2,96.3,93.1,94.1,101.5,-50.5\n" +
		"117,44,1,9.1,249.5,10950,6,99,0,0,-0.09,94.1,95.1,92.1,93.1,99.0,-49.2\n"

	if err := os.WriteFile(csvPath, []byte(csvContent), 0o600); err != nil {
		t.Fatalf("write csv: %v", err)
	}

	pkts, stats, err := LoadPackets(csvPath, 0)
	if err != nil {
		t.Fatalf("LoadPackets(csv) error: %v", err)
	}
	if stats.TotalPackets != 4 || stats.UniqueCars != 2 {
		t.Fatalf("unexpected CSV stats: %+v", stats)
	}
	if pkts[0].SessionTimestampMs != 0 || pkts[2].SessionTimestampMs != 17 {
		t.Fatalf("expected normalized timestamps 0 and 17, got %d and %d", pkts[0].SessionTimestampMs, pkts[2].SessionTimestampMs)
	}
	if pkts[0].CarID != 1 || pkts[0].Flags != 32 || pkts[0].SpeedKmh != 250.2 {
		t.Fatalf("unexpected first CSV packet: %+v", pkts[0])
	}

	// Verify Parquet reading matches CSV identically.
	pqPath := filepath.Join(tmp, "sample.parquet")
	rows := []parquetRow{
		{SessionTimestampMs: 100, CarID: 1, LapNumber: 1, LapDistanceMeters: 10.5, SpeedKmh: 250.2, RPM: 11000, Gear: 6, Throttle: 100, Brake: 0, Flags: 32, SteeringAngle: -0.12, TireTempFL: 95.1, TireTempFR: 96.2, TireTempRL: 93.0, TireTempRR: 94.0, PosX: 100.5, PosY: -50.2},
		{SessionTimestampMs: 100, CarID: 44, LapNumber: 1, LapDistanceMeters: 8.0, SpeedKmh: 248.0, RPM: 10900, Gear: 6, Throttle: 98, Brake: 0, Flags: 0, SteeringAngle: -0.10, TireTempFL: 94.0, TireTempFR: 95.0, TireTempRL: 92.0, TireTempRR: 93.0, PosX: 98.0, PosY: -49.0},
		{SessionTimestampMs: 117, CarID: 1, LapNumber: 1, LapDistanceMeters: 11.6, SpeedKmh: 252.0, RPM: 11100, Gear: 6, Throttle: 100, Brake: 0, Flags: 32, SteeringAngle: -0.11, TireTempFL: 95.2, TireTempFR: 96.3, TireTempRL: 93.1, TireTempRR: 94.1, PosX: 101.5, PosY: -50.5},
	}
	if err := parquet.WriteFile(pqPath, rows); err != nil {
		t.Fatalf("write parquet: %v", err)
	}

	pqPkts, pqStats, err := LoadPackets(pqPath, 1)
	if err != nil {
		t.Fatalf("LoadPackets(parquet) error: %v", err)
	}
	if pqStats.UniqueCars != 1 || pqStats.TotalPackets != 2 {
		t.Fatalf("expected maxCars=1 filter to yield 2 packets for 1 car, got %+v", pqStats)
	}
	if pqPkts[0].CarID != 1 || pqPkts[1].SpeedKmh != 252.0 {
		t.Fatalf("unexpected parquet packets: %+v", pqPkts)
	}
}

func TestRunReplayOverUDP(t *testing.T) {
	srvAddr, err := net.ResolveUDPAddr("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srvConn, err := net.ListenUDP("udp", srvAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer srvConn.Close()

	packets := make([]protocol.TelemetryPacket, 20)
	for i := range packets {
		packets[i] = protocol.TelemetryPacket{
			SessionTimestampMs: uint64(i),
			CarID:              uint16(i + 1),
			LapNumber:          1,
			SpeedKmh:           300.0,
			Gear:               7,
			Throttle:           100,
			Reserved:           [2]byte{protocol.ProtocolVersion, 0},
		}
	}
	stats := LoadStats{TotalPackets: len(packets), UniqueCars: 20, DurationMs: 19, InferredHz: 60}

	received := make(chan protocol.TelemetryPacket, len(packets))
	go func() {
		var buf [128]byte
		for i := 0; i < len(packets); i++ {
			_ = srvConn.SetReadDeadline(time.Now().Add(2 * time.Second))
			n, _, err := srvConn.ReadFromUDP(buf[:])
			if err != nil {
				t.Logf("ReadFromUDP error: %v", err)
				return
			}
			var p protocol.TelemetryPacket
			if err := protocol.Decode(buf[:n], &p); err == nil {
				received <- p
			}
		}
	}()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	res, err := runReplay(context.Background(), packets, stats, ReplayConfig{
		Target: srvConn.LocalAddr().String(),
		Rate:   5000,
	}, logger)
	if err != nil {
		t.Fatalf("runReplay error: %v", err)
	}
	if res.PacketsSent != uint64(len(packets)) {
		t.Fatalf("sent = %d, want %d", res.PacketsSent, len(packets))
	}

	got := 0
	timeout := time.After(2 * time.Second)
	for got < len(packets) {
		select {
		case <-received:
			got++
		case <-timeout:
			t.Fatalf("timed out receiving UDP packets: got %d/%d", got, len(packets))
		}
	}
}
