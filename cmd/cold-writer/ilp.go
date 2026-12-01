package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pitwall/pitwall/internal/protocol"
)

// AppendILPLine formats a TelemetryPacket as a single QuestDB InfluxDB Line Protocol (ILP) row.
func AppendILPLine(dst []byte, table, sessionID string, pkt protocol.TelemetryPacket, timestampNs int64) []byte {
	dst = append(dst, table...)
	dst = append(dst, ",session_id="...)
	dst = appendEscapedTag(dst, sessionID)
	dst = append(dst, ",car_id="...)
	dst = strconv.AppendUint(dst, uint64(pkt.CarID), 10)

	dst = append(dst, " lap_number="...)
	dst = strconv.AppendUint(dst, uint64(pkt.LapNumber), 10)
	dst = append(dst, "i,lap_distance_m="...)
	dst = strconv.AppendFloat(dst, float64(pkt.LapDistanceMeters), 'f', 3, 32)
	dst = append(dst, ",speed_kmh="...)
	dst = strconv.AppendFloat(dst, float64(pkt.SpeedKmh), 'f', 2, 32)
	dst = append(dst, ",rpm="...)
	dst = strconv.AppendUint(dst, uint64(pkt.RPM), 10)
	dst = append(dst, "i,gear="...)
	dst = strconv.AppendInt(dst, int64(pkt.Gear), 10)
	dst = append(dst, "i,throttle="...)
	dst = strconv.AppendUint(dst, uint64(pkt.Throttle), 10)
	dst = append(dst, "i,brake="...)
	dst = strconv.AppendUint(dst, uint64(pkt.Brake), 10)
	dst = append(dst, "i,flags="...)
	dst = strconv.AppendUint(dst, uint64(pkt.Flags), 10)
	dst = append(dst, "i,steering_angle="...)
	dst = strconv.AppendFloat(dst, float64(pkt.SteeringAngle), 'f', 4, 32)
	dst = append(dst, ",tire_temp_fl="...)
	dst = strconv.AppendFloat(dst, float64(pkt.TireTempFL), 'f', 2, 32)
	dst = append(dst, ",tire_temp_fr="...)
	dst = strconv.AppendFloat(dst, float64(pkt.TireTempFR), 'f', 2, 32)
	dst = append(dst, ",tire_temp_rl="...)
	dst = strconv.AppendFloat(dst, float64(pkt.TireTempRL), 'f', 2, 32)
	dst = append(dst, ",tire_temp_rr="...)
	dst = strconv.AppendFloat(dst, float64(pkt.TireTempRR), 'f', 2, 32)
	dst = append(dst, ",pos_x="...)
	dst = strconv.AppendFloat(dst, float64(pkt.PosX), 'f', 3, 32)
	dst = append(dst, ",pos_y="...)
	dst = strconv.AppendFloat(dst, float64(pkt.PosY), 'f', 3, 32)
	dst = append(dst, ",session_ts_ms="...)
	dst = strconv.AppendUint(dst, pkt.SessionTimestampMs, 10)
	dst = append(dst, "i "...)
	dst = strconv.AppendInt(dst, timestampNs, 10)
	dst = append(dst, '\n')
	return dst
}

func appendEscapedTag(dst []byte, s string) []byte {
	if s == "" {
		return append(dst, "default"...)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ',' || c == '=' || c == ' ' {
			dst = append(dst, '\\')
		}
		dst = append(dst, c)
	}
	return dst
}

// ParseSessionFromSubject extracts <session_id> from "telemetry.<session_id>.<car_id>".
func ParseSessionFromSubject(subject string) string {
	parts := strings.Split(subject, ".")
	if len(parts) >= 3 {
		return parts[1]
	}
	return "default"
}

// QuestDBWriter commits ILP batches over QuestDB's HTTP /write endpoint with confirmation.
type QuestDBWriter struct {
	baseURL  string
	writeURL string
	client   *http.Client
}

func NewQuestDBWriter(baseURL string) *QuestDBWriter {
	base := strings.TrimRight(baseURL, "/")
	base = strings.TrimSuffix(base, "/write")
	return &QuestDBWriter{
		baseURL:  base,
		writeURL: base + "/write?precision=ns",
		client: &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        16,
				MaxIdleConnsPerHost: 16,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}
}

// EnsureTable creates the WAL-enabled QuestDB telemetry table if it does not already exist.
func (w *QuestDBWriter) EnsureTable(ctx context.Context, table string) error {
	ddl := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
		session_id SYMBOL CAPACITY 64 CACHE,
		car_id SYMBOL CAPACITY 64 CACHE,
		lap_number LONG,
		lap_distance_m DOUBLE,
		speed_kmh DOUBLE,
		rpm LONG,
		gear LONG,
		throttle LONG,
		brake LONG,
		flags LONG,
		steering_angle DOUBLE,
		tire_temp_fl DOUBLE,
		tire_temp_fr DOUBLE,
		tire_temp_rl DOUBLE,
		tire_temp_rr DOUBLE,
		pos_x DOUBLE,
		pos_y DOUBLE,
		session_ts_ms LONG,
		ts TIMESTAMP
	) TIMESTAMP(ts) PARTITION BY DAY WAL;`, table)

	execURL := w.baseURL + "/exec?query=" + url.QueryEscape(ddl)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, execURL, nil)
	if err != nil {
		return err
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return fmt.Errorf("questdb EnsureTable: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return fmt.Errorf("questdb EnsureTable HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
}

func (w *QuestDBWriter) WriteBatch(ctx context.Context, payload []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.writeURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")

	resp, err := w.client.Do(req)
	if err != nil {
		return fmt.Errorf("post questdb ILP: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return fmt.Errorf("questdb ILP HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
}
