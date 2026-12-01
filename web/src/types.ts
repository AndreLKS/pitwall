export interface DistanceBucket {
  distance_m: number;
  elapsed_ms: number;
  speed_kmh: number;
  throttle: number;
  brake: number;
  gear: number;
  rpm: number;
  pos_x: number;
  pos_y: number;
}

export interface TrackPoint {
  distance_m: number;
  pos_x: number;
  pos_y: number;
}

export interface ReferenceLapSummary {
  session_id: string;
  car_id: number;
  lap_number: number;
  lap_time_ms: number;
  max_distance_m: number;
  sector1_ms: number;
  sector2_ms: number;
  sector3_ms: number;
  bucket_count: number;
}

export interface LapCompletedEvent {
  session_id: string;
  car_id: number;
  lap_number: number;
  lap_time_ms: number;
  sector1_ms: number;
  sector2_ms: number;
  sector3_ms: number;
  max_distance_m: number;
  valid: boolean;
  is_personal_best: boolean;
  is_session_best: boolean;
}

export interface CarTelemetryState {
  car_id: number;
  session_timestamp_ms: number;
  lap_number: number;
  lap_distance_meters: number;
  lap_elapsed_ms: number;
  speed_kmh: number;
  rpm: number;
  gear: number;
  throttle: number;
  brake: number;
  drs: boolean;
  in_pit_lane: boolean;
  steering_angle: number;
  tire_temp_fl: number;
  tire_temp_fr: number;
  tire_temp_rl: number;
  tire_temp_rr: number;
  pos_x: number;
  pos_y: number;
  live_delta_ms: number;
  personal_delta_ms: number;
  has_delta: boolean;
  has_personal_delta: boolean;
  last_lap_ms: number;
  best_lap_ms: number;
  completed_laps: number;
}

export interface SessionSnapshot {
  session_id: string;
  active_cars: number;
  total_laps_completed: number;
  track_length_m: number;
  track_outline: TrackPoint[];
  reference_lap?: ReferenceLapSummary;
  reference_trace?: DistanceBucket[];
  cars: CarTelemetryState[];
  recent_laps: LapCompletedEvent[];
}

export interface WsEnvelope {
  type: "snapshot" | "frame" | "lap_completed" | "reference_lap";
  server_ts_ms: number;
  session_id?: string;
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  data: any;
}
