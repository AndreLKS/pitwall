import { useCallback, useEffect, useRef, useState } from "react";
import type {
  CarTelemetryState,
  DistanceBucket,
  LapCompletedEvent,
  ReferenceLapSummary,
  SessionSnapshot,
  TrackPoint,
  WsEnvelope,
} from "../types";

export type ConnectionStatus = "connecting" | "live" | "reconnecting";

export interface PitWallState {
  status: ConnectionStatus;
  uiHz: number;
  lastServerLatencyMs: number | null;
  sessionId: string;
  trackLengthM: number;
  trackOutline: TrackPoint[];
  referenceLap: ReferenceLapSummary | null;
  referenceTrace: DistanceBucket[];
  cars: CarTelemetryState[];
  recentLaps: LapCompletedEvent[];
  selectedCarId: number | null;
  selectedCarTrace: DistanceBucket[];
  selectCar: (carId: number) => void;
}

function resolveWsUrl(): string {
  const custom = import.meta.env.VITE_WS_URL as string | undefined;
  if (custom) return custom;
  const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
  return `${proto}//${window.location.host}/ws`;
}

function resolveApiBase(): string {
  const custom = import.meta.env.VITE_API_BASE as string | undefined;
  return custom ? custom.replace(/\/$/, "") : "";
}

function sortedBucketsFromMap(map: Map<number, DistanceBucket>): DistanceBucket[] {
  return Array.from(map.entries())
    .sort((a, b) => a[0] - b[0])
    .map(([, v]) => v);
}

export function usePitWallTelemetry(): PitWallState {
  const [status, setStatus] = useState<ConnectionStatus>("connecting");
  const [uiHz, setUiHz] = useState<number>(0);
  const [lastServerLatencyMs, setLastServerLatencyMs] = useState<number | null>(null);

  const [sessionId, setSessionId] = useState<string>("pitwall");
  const [trackLengthM, setTrackLengthM] = useState<number>(4309);
  const [trackOutline, setTrackOutline] = useState<TrackPoint[]>([]);
  const [referenceLap, setReferenceLap] = useState<ReferenceLapSummary | null>(null);
  const [referenceTrace, setReferenceTrace] = useState<DistanceBucket[]>([]);
  const [cars, setCars] = useState<CarTelemetryState[]>([]);
  const [recentLaps, setRecentLaps] = useState<LapCompletedEvent[]>([]);
  const [selectedCarId, setSelectedCarId] = useState<number | null>(null);
  const [selectedCarTrace, setSelectedCarTrace] = useState<DistanceBucket[]>([]);

  const selectedCarRef = useRef<number | null>(null);
  const activeTraceMapRef = useRef<Map<number, DistanceBucket>>(new Map());
  const activeTraceLapRef = useRef<number>(-1);
  const activeTraceLastDistRef = useRef<number>(-1);
  const frameCounterRef = useRef<number>(0);

  const loadCarCurrentLap = useCallback(async (carId: number) => {
    try {
      const resp = await fetch(`${resolveApiBase()}/api/cars/${carId}/lap`);
      if (!resp.ok) return;
      const payload = (await resp.json()) as { car_id: number; trace: DistanceBucket[] | null };
      if (selectedCarRef.current !== carId) return;
      const map = new Map<number, DistanceBucket>();
      for (const b of payload.trace ?? []) {
        const idx = Math.floor(b.distance_m / 5);
        map.set(idx, b);
      }
      activeTraceMapRef.current = map;
      setSelectedCarTrace(sortedBucketsFromMap(map));
    } catch {
      // Ignore transient network errors; live frames will populate the trace.
    }
  }, []);

  const selectCar = useCallback(
    (carId: number) => {
      selectedCarRef.current = carId;
      setSelectedCarId(carId);
      activeTraceMapRef.current = new Map();
      activeTraceLapRef.current = -1;
      activeTraceLastDistRef.current = -1;
      setSelectedCarTrace([]);
      void loadCarCurrentLap(carId);
    },
    [loadCarCurrentLap]
  );

  // Measure actual WebSocket frame rate once per second.
  useEffect(() => {
    const id = window.setInterval(() => {
      setUiHz(frameCounterRef.current);
      frameCounterRef.current = 0;
    }, 1000);
    return () => window.clearInterval(id);
  }, []);

  useEffect(() => {
    let ws: WebSocket | null = null;
    let reconnectTimer: number | null = null;
    let closed = false;
    let attempt = 0;

    const ingestSelectedCarSample = (car: CarTelemetryState) => {
      const lapChanged = activeTraceLapRef.current !== -1 && car.lap_number !== activeTraceLapRef.current;
      const distWrapped =
        activeTraceLastDistRef.current > 400 &&
        car.lap_distance_meters < activeTraceLastDistRef.current - 400;

      if (lapChanged || distWrapped) {
        activeTraceMapRef.current.clear();
      }
      activeTraceLapRef.current = car.lap_number;
      activeTraceLastDistRef.current = car.lap_distance_meters;

      const idx = Math.max(0, Math.floor(car.lap_distance_meters / 5));
      activeTraceMapRef.current.set(idx, {
        distance_m: car.lap_distance_meters,
        elapsed_ms: car.lap_elapsed_ms,
        speed_kmh: car.speed_kmh,
        throttle: car.throttle,
        brake: car.brake,
        gear: car.gear,
        rpm: car.rpm,
        pos_x: car.pos_x,
        pos_y: car.pos_y,
      });

      setSelectedCarTrace(sortedBucketsFromMap(activeTraceMapRef.current));
    };

    const connect = () => {
      if (closed) return;
      setStatus(attempt === 0 ? "connecting" : "reconnecting");
      ws = new WebSocket(resolveWsUrl());

      ws.onopen = () => {
        attempt = 0;
        setStatus("live");
      };

      ws.onmessage = (ev: MessageEvent<string>) => {
        let msg: WsEnvelope;
        try {
          msg = JSON.parse(ev.data) as WsEnvelope;
        } catch {
          return;
        }

        if (msg.server_ts_ms) {
          const skew = Math.max(0, Date.now() - msg.server_ts_ms);
          if (skew < 5000) {
            setLastServerLatencyMs(skew);
          }
        }

        if (msg.type === "snapshot") {
          const snap = msg.data as SessionSnapshot;
          if (snap.session_id) setSessionId(snap.session_id);
          if (snap.track_length_m && snap.track_length_m > 1000) {
            setTrackLengthM(snap.track_length_m);
          }
          if (snap.track_outline?.length) setTrackOutline(snap.track_outline);
          if (snap.reference_lap) setReferenceLap(snap.reference_lap);
          if (snap.reference_trace?.length) setReferenceTrace(snap.reference_trace);
          if (snap.cars) setCars(snap.cars);
          if (snap.recent_laps) setRecentLaps(snap.recent_laps.slice(-15).reverse());

          if (selectedCarRef.current === null && snap.cars?.length) {
            const preferred =
              snap.reference_lap?.car_id ??
              snap.cars.find((c) => c.car_id === 1)?.car_id ??
              snap.cars[0].car_id;
            selectCar(preferred);
          } else if (selectedCarRef.current !== null) {
            void loadCarCurrentLap(selectedCarRef.current);
          }
          return;
        }

        if (msg.type === "reference_lap") {
          const payload = msg.data as {
            summary: ReferenceLapSummary;
            trace: DistanceBucket[];
            track_outline: TrackPoint[];
          };
          if (payload.summary) {
            setReferenceLap(payload.summary);
            if (payload.summary.max_distance_m > 1000) {
              setTrackLengthM(payload.summary.max_distance_m);
            }
          }
          if (payload.trace?.length) setReferenceTrace(payload.trace);
          if (payload.track_outline?.length) setTrackOutline(payload.track_outline);
          return;
        }

        if (msg.type === "lap_completed") {
          const lapEv = msg.data as LapCompletedEvent;
          setRecentLaps((prev) => [lapEv, ...prev].slice(0, 15));
          return;
        }

        if (msg.type === "frame") {
          frameCounterRef.current += 1;
          if (msg.session_id) setSessionId(msg.session_id);
          const nextCars = (msg.data?.cars ?? []) as CarTelemetryState[];
          setCars(nextCars);

          if (selectedCarRef.current === null && nextCars.length > 0) {
            const preferred = nextCars.find((c) => c.car_id === 1)?.car_id ?? nextCars[0].car_id;
            selectCar(preferred);
            return;
          }

          if (selectedCarRef.current !== null) {
            const focused = nextCars.find((c) => c.car_id === selectedCarRef.current);
            if (focused) {
              ingestSelectedCarSample(focused);
            }
          }
        }
      };

      ws.onclose = () => {
        if (closed) return;
        setStatus("reconnecting");
        attempt += 1;
        const delay = Math.min(5000, 400 * Math.pow(1.6, attempt));
        reconnectTimer = window.setTimeout(connect, delay);
      };

      ws.onerror = () => {
        ws?.close();
      };
    };

    connect();
    return () => {
      closed = true;
      if (reconnectTimer !== null) window.clearTimeout(reconnectTimer);
      ws?.close();
    };
  }, [loadCarCurrentLap, selectCar]);

  return {
    status,
    uiHz,
    lastServerLatencyMs,
    sessionId,
    trackLengthM,
    trackOutline,
    referenceLap,
    referenceTrace,
    cars,
    recentLaps,
    selectedCarId,
    selectedCarTrace,
    selectCar,
  };
}
