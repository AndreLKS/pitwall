package main

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pitwall/pitwall/internal/engine"
)

type wsEnvelope struct {
	Type       string `json:"type"`
	ServerTsMs int64  `json:"server_ts_ms"`
	SessionID  string `json:"session_id,omitempty"`
	Data       any    `json:"data,omitempty"`
}

type referenceLapPayload struct {
	Summary      engine.ReferenceLapSummary `json:"summary"`
	Trace        []engine.DistanceBucket    `json:"trace"`
	TrackOutline []engine.TrackPoint        `json:"track_outline"`
}

type framePayload struct {
	Cars []engine.CarTelemetryState `json:"cars"`
}

func buildHandler(eng *engine.TrackEngine, hub *Hub, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})

	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			logger.Warn("websocket upgrade failed", "err", err)
			return
		}
		snap := eng.Snapshot()
		initBytes, err := json.Marshal(wsEnvelope{
			Type:       "snapshot",
			ServerTsMs: time.Now().UnixMilli(),
			SessionID:  snap.SessionID,
			Data:       snap,
		})
		if err != nil {
			logger.Warn("marshal initial snapshot failed", "err", err)
			initBytes = nil
		}
		hub.Register(conn, initBytes)
	})

	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, eng.Snapshot())
	})

	mux.HandleFunc("/api/reference-lap", func(w http.ResponseWriter, r *http.Request) {
		snap := eng.Snapshot()
		if snap.ReferenceLap == nil {
			writeJSON(w, map[string]any{"available": false})
			return
		}
		writeJSON(w, map[string]any{
			"available":     true,
			"summary":       snap.ReferenceLap,
			"trace":         snap.ReferenceTrace,
			"track_outline": snap.TrackOutline,
		})
	})

	mux.HandleFunc("/api/cars/", func(w http.ResponseWriter, r *http.Request) {
		// Expect /api/cars/{car_id}/lap
		trimmed := strings.TrimPrefix(r.URL.Path, "/api/cars/")
		parts := strings.Split(strings.Trim(trimmed, "/"), "/")
		if len(parts) != 2 || parts[1] != "lap" {
			http.NotFound(w, r)
			return
		}
		id64, err := strconv.ParseUint(parts[0], 10, 16)
		if err != nil {
			http.Error(w, "invalid car_id", http.StatusBadRequest)
			return
		}
		trace, ok := eng.CarCurrentLapTrace(uint16(id64))
		if !ok {
			http.Error(w, "car not found", http.StatusNotFound)
			return
		}
		writeJSON(w, map[string]any{
			"car_id": uint16(id64),
			"trace":  trace,
		})
	})

	return withCORS(mux)
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	_ = enc.Encode(v)
}

func marshalFrame(sessionID string, cars []engine.CarTelemetryState) ([]byte, error) {
	return json.Marshal(wsEnvelope{
		Type:       "frame",
		ServerTsMs: time.Now().UnixMilli(),
		SessionID:  sessionID,
		Data:       framePayload{Cars: cars},
	})
}

func marshalLapCompleted(ev *engine.LapCompletedEvent) ([]byte, error) {
	return json.Marshal(wsEnvelope{
		Type:       "lap_completed",
		ServerTsMs: time.Now().UnixMilli(),
		SessionID:  ev.SessionID,
		Data:       ev,
	})
}

func marshalReferenceLap(snap engine.SessionSnapshot) ([]byte, error) {
	if snap.ReferenceLap == nil {
		return nil, nil
	}
	return json.Marshal(wsEnvelope{
		Type:       "reference_lap",
		ServerTsMs: time.Now().UnixMilli(),
		SessionID:  snap.SessionID,
		Data: referenceLapPayload{
			Summary:      *snap.ReferenceLap,
			Trace:        snap.ReferenceTrace,
			TrackOutline: snap.TrackOutline,
		},
	})
}
