package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pitwall/pitwall/internal/protocol"
)

func TestAppendILPLineAndWriteBatch(t *testing.T) {
	pkt := protocol.TelemetryPacket{
		SessionTimestampMs: 12345,
		CarID:              44,
		LapNumber:          2,
		LapDistanceMeters:  1520.25,
		SpeedKmh:           298.5,
		RPM:                11400,
		Gear:               -1,
		Throttle:           0,
		Brake:              100,
		Flags:              protocol.FlagDRSActive,
		SteeringAngle:      -0.3125,
		TireTempFL:         98.2,
		TireTempFR:         101.4,
		TireTempRL:         95.0,
		TireTempRR:         96.8,
		PosX:               -320.5,
		PosY:               410.75,
	}

	line := string(AppendILPLine(nil, "race_telemetry", "interlagos_2023", pkt, 1700000000000000000))
	wantPrefix := "race_telemetry,session_id=interlagos_2023,car_id=44 "
	if !strings.HasPrefix(line, wantPrefix) {
		t.Fatalf("ILP line prefix mismatch:\ngot:  %q\nwant: %q", line, wantPrefix)
	}
	for _, token := range []string{
		"lap_number=2i",
		"gear=-1i",
		"brake=100i",
		"steering_angle=-0.3125",
		"session_ts_ms=12345i",
		" 1700000000000000000\n",
	} {
		if !strings.Contains(line, token) {
			t.Errorf("ILP line missing expected token %q: %s", token, line)
		}
	}

	if got := ParseSessionFromSubject("telemetry.interlagos_2023.44"); got != "interlagos_2023" {
		t.Fatalf("ParseSessionFromSubject = %q, want interlagos_2023", got)
	}

	var receivedBody string
	var receivedQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedQuery = r.URL.RawQuery
		b, _ := io.ReadAll(r.Body)
		receivedBody = string(b)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	writer := NewQuestDBWriter(srv.URL)
	if err := writer.WriteBatch(context.Background(), []byte(line)); err != nil {
		t.Fatalf("WriteBatch error: %v", err)
	}
	if receivedQuery != "precision=ns" {
		t.Fatalf("query = %q, want precision=ns", receivedQuery)
	}
	if receivedBody != line {
		t.Fatalf("received body mismatch")
	}
}
