package main

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/parquet-go/parquet-go"
	"github.com/pitwall/pitwall/internal/protocol"
)

type LoadStats struct {
	TotalPackets int
	UniqueCars   int
	DurationMs   uint64
	InferredHz   float64
	CarIDs       []uint16
}

type parquetRow struct {
	SessionTimestampMs uint64  `parquet:"session_timestamp_ms"`
	CarID              uint16  `parquet:"car_id"`
	LapNumber          uint16  `parquet:"lap_number"`
	LapDistanceMeters  float32 `parquet:"lap_distance_meters"`
	SpeedKmh           float32 `parquet:"speed_kmh"`
	RPM                uint16  `parquet:"rpm"`
	Gear               int8    `parquet:"gear"`
	Throttle           uint8   `parquet:"throttle"`
	Brake              uint8   `parquet:"brake"`
	Flags              uint8   `parquet:"flags"`
	SteeringAngle      float32 `parquet:"steering_angle"`
	TireTempFL         float32 `parquet:"tire_temp_fl"`
	TireTempFR         float32 `parquet:"tire_temp_fr"`
	TireTempRL         float32 `parquet:"tire_temp_rl"`
	TireTempRR         float32 `parquet:"tire_temp_rr"`
	PosX               float32 `parquet:"pos_x"`
	PosY               float32 `parquet:"pos_y"`
}

func LoadPackets(path string, maxCars int) ([]protocol.TelemetryPacket, LoadStats, error) {
	ext := strings.ToLower(filepath.Ext(path))
	var (
		packets []protocol.TelemetryPacket
		err     error
	)

	switch ext {
	case ".csv":
		packets, err = loadCSV(path)
	case ".parquet":
		packets, err = loadParquet(path)
	default:
		return nil, LoadStats{}, fmt.Errorf("unsupported dataset extension %q (expected .csv or .parquet)", ext)
	}
	if err != nil {
		return nil, LoadStats{}, err
	}
	if len(packets) == 0 {
		return nil, LoadStats{}, fmt.Errorf("dataset %q contains zero telemetry packets", path)
	}

	// Ensure chronological order by SessionTimestampMs, then CarID.
	if !sort.SliceIsSorted(packets, func(i, j int) bool {
		if packets[i].SessionTimestampMs == packets[j].SessionTimestampMs {
			return packets[i].CarID < packets[j].CarID
		}
		return packets[i].SessionTimestampMs < packets[j].SessionTimestampMs
	}) {
		sort.SliceStable(packets, func(i, j int) bool {
			if packets[i].SessionTimestampMs == packets[j].SessionTimestampMs {
				return packets[i].CarID < packets[j].CarID
			}
			return packets[i].SessionTimestampMs < packets[j].SessionTimestampMs
		})
	}

	// Discover unique cars in deterministic order and apply optional --cars cap.
	carSet := make(map[uint16]struct{}, 24)
	carOrder := make([]uint16, 0, 24)
	for i := range packets {
		cid := packets[i].CarID
		if _, ok := carSet[cid]; !ok {
			carSet[cid] = struct{}{}
			carOrder = append(carOrder, cid)
		}
	}

	if maxCars > 0 && len(carOrder) > maxCars {
		allowed := make(map[uint16]struct{}, maxCars)
		carOrder = carOrder[:maxCars]
		for _, cid := range carOrder {
			allowed[cid] = struct{}{}
		}
		filtered := packets[:0]
		for i := range packets {
			if _, ok := allowed[packets[i].CarID]; ok {
				filtered = append(filtered, packets[i])
			}
		}
		packets = filtered
	}

	// Normalize base timestamp to 0 and estimate per-car sampling frequency.
	minTs := packets[0].SessionTimestampMs
	maxTs := packets[len(packets)-1].SessionTimestampMs
	for i := range packets {
		packets[i].SessionTimestampMs -= minTs
		packets[i].Reserved[0] = protocol.ProtocolVersion
	}

	inferredHz := estimatePerCarHz(packets)
	stats := LoadStats{
		TotalPackets: len(packets),
		UniqueCars:   len(carOrder),
		DurationMs:   maxTs - minTs,
		InferredHz:   inferredHz,
		CarIDs:       carOrder,
	}
	return packets, stats, nil
}

func estimatePerCarHz(packets []protocol.TelemetryPacket) float64 {
	if len(packets) < 2 {
		return 60.0
	}
	firstCar := packets[0].CarID
	var (
		prevTs    uint64
		hasPrev   bool
		totalDt   uint64
		dtSamples uint64
	)
	for i := range packets {
		if packets[i].CarID != firstCar {
			continue
		}
		ts := packets[i].SessionTimestampMs
		if hasPrev && ts > prevTs {
			dt := ts - prevTs
			if dt > 0 && dt < 1000 {
				totalDt += dt
				dtSamples++
				if dtSamples >= 200 {
					break
				}
			}
		}
		prevTs = ts
		hasPrev = true
	}
	if dtSamples == 0 || totalDt == 0 {
		return 60.0
	}
	avgMs := float64(totalDt) / float64(dtSamples)
	return 1000.0 / avgMs
}

func loadParquet(path string) ([]protocol.TelemetryPacket, error) {
	rows, err := parquet.ReadFile[parquetRow](path)
	if err != nil {
		return nil, fmt.Errorf("read parquet %q: %w", path, err)
	}
	packets := make([]protocol.TelemetryPacket, len(rows))
	for i, r := range rows {
		packets[i] = protocol.TelemetryPacket{
			SessionTimestampMs: r.SessionTimestampMs,
			CarID:              r.CarID,
			LapNumber:          r.LapNumber,
			LapDistanceMeters:  r.LapDistanceMeters,
			SpeedKmh:           r.SpeedKmh,
			RPM:                r.RPM,
			Gear:               r.Gear,
			Throttle:           r.Throttle,
			Brake:              r.Brake,
			Flags:              r.Flags,
			Reserved:           [2]byte{protocol.ProtocolVersion, 0},
			SteeringAngle:      r.SteeringAngle,
			TireTempFL:         r.TireTempFL,
			TireTempFR:         r.TireTempFR,
			TireTempRL:         r.TireTempRL,
			TireTempRR:         r.TireTempRR,
			PosX:               r.PosX,
			PosY:               r.PosY,
		}
	}
	return packets, nil
}

func loadCSV(path string) ([]protocol.TelemetryPacket, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open csv %q: %w", path, err)
	}
	defer f.Close()

	r := csv.NewReader(f)
	r.ReuseRecord = true

	header, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("read csv header: %w", err)
	}
	colIdx := make(map[string]int, len(header))
	for i, name := range header {
		colIdx[strings.TrimSpace(strings.ToLower(name))] = i
	}

	required := []string{
		"session_timestamp_ms", "car_id", "lap_number", "lap_distance_meters",
		"speed_kmh", "rpm", "gear", "throttle", "brake",
		"steering_angle", "tire_temp_fl", "tire_temp_fr", "tire_temp_rl", "tire_temp_rr",
		"pos_x", "pos_y",
	}
	for _, col := range required {
		if _, ok := colIdx[col]; !ok {
			return nil, fmt.Errorf("csv missing required column %q", col)
		}
	}

	idxTs := colIdx["session_timestamp_ms"]
	idxCar := colIdx["car_id"]
	idxLap := colIdx["lap_number"]
	idxDist := colIdx["lap_distance_meters"]
	idxSpeed := colIdx["speed_kmh"]
	idxRPM := colIdx["rpm"]
	idxGear := colIdx["gear"]
	idxThr := colIdx["throttle"]
	idxBrk := colIdx["brake"]
	idxFlags, hasFlags := colIdx["flags"]
	idxSteer := colIdx["steering_angle"]
	idxFL := colIdx["tire_temp_fl"]
	idxFR := colIdx["tire_temp_fr"]
	idxRL := colIdx["tire_temp_rl"]
	idxRR := colIdx["tire_temp_rr"]
	idxX := colIdx["pos_x"]
	idxY := colIdx["pos_y"]

	packets := make([]protocol.TelemetryPacket, 0, 65536)
	lineNum := 1
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read csv row %d: %w", lineNum+1, err)
		}
		lineNum++

		var pkt protocol.TelemetryPacket
		var perr error
		if pkt.SessionTimestampMs, perr = parseUint64(rec[idxTs]); perr != nil {
			return nil, fmt.Errorf("row %d session_timestamp_ms: %w", lineNum, perr)
		}
		if v, err := parseUint64(rec[idxCar]); err != nil {
			return nil, fmt.Errorf("row %d car_id: %w", lineNum, err)
		} else {
			pkt.CarID = uint16(v)
		}
		if v, err := parseUint64(rec[idxLap]); err != nil {
			return nil, fmt.Errorf("row %d lap_number: %w", lineNum, err)
		} else {
			pkt.LapNumber = uint16(v)
		}
		if pkt.LapDistanceMeters, perr = parseFloat32(rec[idxDist]); perr != nil {
			return nil, fmt.Errorf("row %d lap_distance_meters: %w", lineNum, perr)
		}
		if pkt.SpeedKmh, perr = parseFloat32(rec[idxSpeed]); perr != nil {
			return nil, fmt.Errorf("row %d speed_kmh: %w", lineNum, perr)
		}
		if v, err := parseUint64(rec[idxRPM]); err != nil {
			return nil, fmt.Errorf("row %d rpm: %w", lineNum, err)
		} else {
			pkt.RPM = uint16(v)
		}
		if v, err := parseInt64(rec[idxGear]); err != nil {
			return nil, fmt.Errorf("row %d gear: %w", lineNum, err)
		} else {
			pkt.Gear = int8(v)
		}
		if v, err := parseUint64(rec[idxThr]); err != nil {
			return nil, fmt.Errorf("row %d throttle: %w", lineNum, err)
		} else {
			pkt.Throttle = uint8(v)
		}
		if v, err := parseUint64(rec[idxBrk]); err != nil {
			return nil, fmt.Errorf("row %d brake: %w", lineNum, err)
		} else {
			pkt.Brake = uint8(v)
		}
		if hasFlags {
			if v, err := parseUint64(rec[idxFlags]); err == nil {
				pkt.Flags = uint8(v)
			}
		}
		pkt.Reserved[0] = protocol.ProtocolVersion
		if pkt.SteeringAngle, perr = parseFloat32(rec[idxSteer]); perr != nil {
			return nil, fmt.Errorf("row %d steering_angle: %w", lineNum, perr)
		}
		if pkt.TireTempFL, perr = parseFloat32(rec[idxFL]); perr != nil {
			return nil, fmt.Errorf("row %d tire_temp_fl: %w", lineNum, perr)
		}
		if pkt.TireTempFR, perr = parseFloat32(rec[idxFR]); perr != nil {
			return nil, fmt.Errorf("row %d tire_temp_fr: %w", lineNum, perr)
		}
		if pkt.TireTempRL, perr = parseFloat32(rec[idxRL]); perr != nil {
			return nil, fmt.Errorf("row %d tire_temp_rl: %w", lineNum, perr)
		}
		if pkt.TireTempRR, perr = parseFloat32(rec[idxRR]); perr != nil {
			return nil, fmt.Errorf("row %d tire_temp_rr: %w", lineNum, perr)
		}
		if pkt.PosX, perr = parseFloat32(rec[idxX]); perr != nil {
			return nil, fmt.Errorf("row %d pos_x: %w", lineNum, perr)
		}
		if pkt.PosY, perr = parseFloat32(rec[idxY]); perr != nil {
			return nil, fmt.Errorf("row %d pos_y: %w", lineNum, perr)
		}

		packets = append(packets, pkt)
	}

	return packets, nil
}

func parseUint64(s string) (uint64, error) {
	s = strings.TrimSpace(s)
	if v, err := strconv.ParseUint(s, 10, 64); err == nil {
		return v, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, err
	}
	if f < 0 {
		return 0, nil
	}
	return uint64(f + 0.5), nil
}

func parseInt64(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		return v, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, err
	}
	return int64(f), nil
}

func parseFloat32(s string) (float32, error) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 32)
	return float32(f), err
}
