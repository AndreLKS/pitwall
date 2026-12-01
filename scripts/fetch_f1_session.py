#!/usr/bin/env python3
"""
PitWall F1 Session Telemetry Fetcher (RF-01 / RF-03)

Downloads real Formula 1 telemetry (2023+), resamples each lap to a target
high-frequency cadence (60Hz–100Hz), synthesizes physically plausible steering
angle (from track curvature) and tire temperatures (from cornering, braking,
and traction thermal load, since F1 broadcast telemetry omits those channels),
and exports a unified dataset in CSV or Parquet ready for cmd/udp-replayer.

Data sources (--source):
  - auto (default): uses FastF1 when F1_USERNAME & F1_PASSWORD are set,
    otherwise uses OpenF1 (https://api.openf1.org/v1), which serves official
    historical F1 telemetry without requiring an F1 TV account.
  - fastf1: forces FastF1
  - openf1: forces OpenF1
"""

from __future__ import annotations

import argparse
import hashlib
import json
import math
import os
import sys
import time
import unicodedata
import urllib.error
import urllib.parse
import urllib.request
from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import Any, List

import fastf1
import numpy as np
import pandas as pd


COLUMNS = [
    "session_timestamp_ms",
    "car_id",
    "lap_number",
    "lap_distance_meters",
    "speed_kmh",
    "rpm",
    "gear",
    "throttle",
    "brake",
    "flags",
    "steering_angle",
    "tire_temp_fl",
    "tire_temp_fr",
    "tire_temp_rl",
    "tire_temp_rr",
    "pos_x",
    "pos_y",
]

FLAG_DRS_ACTIVE = 1 << 5
OPENF1_BASE = "https://api.openf1.org/v1"


def normalize_text(text: str) -> str:
    nfkd = unicodedata.normalize("NFKD", text)
    return "".join(c for c in nfkd if not unicodedata.combining(c)).lower().strip()


def smooth(arr: np.ndarray, window: int) -> np.ndarray:
    if window <= 1 or len(arr) < window:
        return arr
    kernel = np.ones(window, dtype=np.float64) / window
    return np.convolve(arr, kernel, mode="same")


def derive_steering_and_tires(
    pos_x: np.ndarray,
    pos_y: np.ndarray,
    speed_kmh: np.ndarray,
    throttle: np.ndarray,
    brake: np.ndarray,
    dt: float,
    car_seed: int,
) -> tuple[np.ndarray, np.ndarray, np.ndarray, np.ndarray, np.ndarray]:
    """Derive realistic steering angle (rad) and 4-wheel tire temps (°C)."""
    n = len(pos_x)
    if n < 5:
        zeros = np.zeros(n, dtype=np.float32)
        base = np.full(n, 92.0, dtype=np.float32)
        return zeros, base, base.copy(), base.copy(), base.copy()

    win = max(5, int(round(0.25 / max(dt, 1e-3))))
    if win % 2 == 0:
        win += 1
    sx = smooth(pos_x.astype(np.float64), win)
    sy = smooth(pos_y.astype(np.float64), win)

    dx = np.gradient(sx, dt)
    dy = np.gradient(sy, dt)
    ddx = np.gradient(dx, dt)
    ddy = np.gradient(dy, dt)

    speed_sq = dx * dx + dy * dy
    denom = np.power(np.maximum(speed_sq, 1.0), 1.5)
    curvature = (dx * ddy - dy * ddx) / denom
    curvature = np.clip(curvature, -0.08, 0.08)

    steering = np.clip(np.arctan(curvature * 3.6) * 6.5, -1.75, 1.75)
    steering = smooth(steering, max(3, win // 2))

    v_ms = speed_kmh.astype(np.float64) / 3.6
    lat_g = np.clip(curvature * (v_ms * v_ms) / 9.81, -5.5, 5.5)

    rng_offset = ((car_seed % 7) - 3) * 0.6
    t_fl = np.empty(n, dtype=np.float64)
    t_fr = np.empty(n, dtype=np.float64)
    t_rl = np.empty(n, dtype=np.float64)
    t_rr = np.empty(n, dtype=np.float64)

    fl = 92.0 + rng_offset
    fr = 93.0 + rng_offset
    rl = 90.0 + rng_offset
    rr = 91.0 + rng_offset
    ambient = 32.0

    for i in range(n):
        lg = lat_g[i]
        abs_lg = abs(lg)
        brk = brake[i] / 100.0
        thr = throttle[i] / 100.0
        cool = 0.032 * (1.0 + v_ms[i] / 55.0)

        right_load = max(0.0, lg)
        left_load = max(0.0, -lg)

        d_fl = (1.6 * left_load + 0.4 * abs_lg + 3.2 * brk + 0.02 * v_ms[i] - cool * (fl - ambient)) * dt
        d_fr = (1.6 * right_load + 0.4 * abs_lg + 3.2 * brk + 0.02 * v_ms[i] - cool * (fr - ambient)) * dt
        d_rl = (1.4 * left_load + 0.35 * abs_lg + 1.1 * brk + 2.1 * thr + 0.018 * v_ms[i] - cool * (rl - ambient)) * dt
        d_rr = (1.4 * right_load + 0.35 * abs_lg + 1.1 * brk + 2.1 * thr + 0.018 * v_ms[i] - cool * (rr - ambient)) * dt

        fl = min(125.0, max(65.0, fl + d_fl))
        fr = min(125.0, max(65.0, fr + d_fr))
        rl = min(125.0, max(65.0, rl + d_rl))
        rr = min(125.0, max(65.0, rr + d_rr))

        t_fl[i] = fl
        t_fr[i] = fr
        t_rl[i] = rl
        t_rr[i] = rr

    return (
        steering.astype(np.float32),
        t_fl.astype(np.float32),
        t_fr.astype(np.float32),
        t_rl.astype(np.float32),
        t_rr.astype(np.float32),
    )


def build_resampled_lap(
    t_sec: np.ndarray,
    speed_vals: np.ndarray,
    rpm_vals: np.ndarray,
    throttle_vals: np.ndarray,
    brake_vals: np.ndarray,
    gear_vals: np.ndarray,
    drs_vals: np.ndarray,
    pos_t_sec: np.ndarray,
    pos_x_m: np.ndarray,
    pos_y_m: np.ndarray,
    car_id: int,
    lap_number: int,
    base_timestamp_ms: float,
    hz: int,
    duration_override: float | None = None,
    distance_vals: np.ndarray | None = None,
) -> pd.DataFrame | None:
    """Resample raw lap channels onto a uniform high-frequency grid."""
    if len(t_sec) < 10:
        return None

    keep = np.concatenate(([True], np.diff(t_sec) > 1e-6))
    t_sec = t_sec[keep]
    speed_vals = speed_vals[keep]
    rpm_vals = rpm_vals[keep]
    throttle_vals = throttle_vals[keep]
    brake_vals = brake_vals[keep]
    gear_vals = gear_vals[keep]
    drs_vals = drs_vals[keep]
    if distance_vals is not None:
        distance_vals = distance_vals[keep]

    if len(t_sec) < 10:
        return None

    duration = float(duration_override) if duration_override and duration_override > 0 else float(t_sec[-1] - t_sec[0])
    if duration < 20.0 or duration > 300.0:
        return None

    dt = 1.0 / float(hz)
    grid = np.arange(0.0, duration, dt, dtype=np.float64)
    if len(grid) < 10:
        return None

    speed = np.clip(np.interp(grid, t_sec, speed_vals), 0.0, 400.0)
    rpm = np.clip(np.interp(grid, t_sec, rpm_vals), 0.0, 20000.0)
    throttle = np.clip(np.interp(grid, t_sec, throttle_vals), 0.0, 100.0)
    brake = np.clip(np.interp(grid, t_sec, brake_vals), 0.0, 100.0)

    idx = np.clip(np.searchsorted(t_sec, grid, side="left"), 0, len(gear_vals) - 1)
    gear = np.clip(gear_vals[idx], -1, 8)
    drs = drs_vals[idx]
    flags = np.where(drs >= 10, FLAG_DRS_ACTIVE, 0).astype(np.uint8)

    if len(pos_t_sec) >= 5:
        pkeep = np.concatenate(([True], np.diff(pos_t_sec) > 1e-6))
        pos_x = np.interp(grid, pos_t_sec[pkeep], pos_x_m[pkeep])
        pos_y = np.interp(grid, pos_t_sec[pkeep], pos_y_m[pkeep])
    else:
        pos_x = np.zeros(len(grid), dtype=np.float64)
        pos_y = np.zeros(len(grid), dtype=np.float64)

    if distance_vals is not None and len(distance_vals) == len(t_sec):
        distance = np.maximum(0.0, np.interp(grid, t_sec, distance_vals))
    else:
        # Integrate speed (m/s) over uniform dt (matches FastF1 add_distance methodology).
        v_ms = speed / 3.6
        distance = np.concatenate(([0.0], np.cumsum(0.5 * (v_ms[:-1] + v_ms[1:]) * dt)))

    steering, t_fl, t_fr, t_rl, t_rr = derive_steering_and_tires(
        pos_x, pos_y, speed, throttle, brake, dt, car_id
    )

    timestamps_ms = np.round(base_timestamp_ms + grid * 1000.0).astype(np.uint64)

    return pd.DataFrame(
        {
            "session_timestamp_ms": timestamps_ms,
            "car_id": np.full(len(grid), car_id, dtype=np.uint16),
            "lap_number": np.full(len(grid), lap_number, dtype=np.uint16),
            "lap_distance_meters": np.round(distance, 3).astype(np.float32),
            "speed_kmh": np.round(speed, 2).astype(np.float32),
            "rpm": np.round(rpm).astype(np.uint16),
            "gear": gear.astype(np.int8),
            "throttle": np.round(throttle).astype(np.uint8),
            "brake": np.round(brake).astype(np.uint8),
            "flags": flags,
            "steering_angle": np.round(steering, 4).astype(np.float32),
            "tire_temp_fl": np.round(t_fl, 2).astype(np.float32),
            "tire_temp_fr": np.round(t_fr, 2).astype(np.float32),
            "tire_temp_rl": np.round(t_rl, 2).astype(np.float32),
            "tire_temp_rr": np.round(t_rr, 2).astype(np.float32),
            "pos_x": np.round(pos_x, 3).astype(np.float32),
            "pos_y": np.round(pos_y, 3).astype(np.float32),
        }
    )


# ---------------------------------------------------------------------------
# Source 1: FastF1 (uses F1_USERNAME / F1_PASSWORD when required by F1 API)
# ---------------------------------------------------------------------------

def pick_driver_laps(session, driver: str) -> pd.DataFrame:
    if hasattr(session.laps, "pick_drivers"):
        return session.laps.pick_drivers(driver)
    return session.laps.pick_driver(driver)


def fetch_via_fastf1(args: argparse.Namespace, cache_dir: Path, sync_start: bool) -> tuple[List[pd.DataFrame], int]:
    fastf1.Cache.enable_cache(str(cache_dir))
    print(f"[PitWall FastF1] Loading {args.year} {args.gp} ({args.session})...")
    session = fastf1.get_session(args.year, args.gp, args.session)
    session.load(laps=True, telemetry=True, weather=False, messages=False)

    drivers = list(session.drivers)[: args.max_cars]
    print(f"[PitWall FastF1] Found {len(session.drivers)} drivers; exporting up to {len(drivers)} cars at {args.hz}Hz...")

    frames: List[pd.DataFrame] = []
    exported_cars = 0

    for idx, drv in enumerate(drivers):
        try:
            car_id = int(drv)
        except ValueError:
            continue

        drv_laps = pick_driver_laps(session, drv)
        if drv_laps.empty:
            continue

        valid = drv_laps.dropna(subset=["LapTime", "LapNumber"])
        if args.start_lap > 0:
            valid = valid[valid["LapNumber"] >= args.start_lap]
        if hasattr(valid, "pick_wo_box"):
            no_box = valid.pick_wo_box()
            if not no_box.empty:
                valid = no_box
        if valid.empty:
            continue

        valid = valid.sort_values("LapNumber").head(args.max_laps)
        car_frames: List[pd.DataFrame] = []
        running_ms = float(idx * 250.0) if sync_start else 0.0

        for lap_seq, (_, lap) in enumerate(valid.iterrows(), start=1):
            try:
                tel = lap.get_telemetry()
            except Exception as exc:
                print(f"  [warn] Car #{car_id} lap {lap.get('LapNumber')}: telemetry unavailable ({exc})")
                continue
            if tel is None or tel.empty or "Time" not in tel.columns:
                continue

            if sync_start:
                base_ms = running_ms
                lap_num_out = lap_seq
            else:
                lap_start = lap.get("LapStartTime")
                if pd.isna(lap_start):
                    continue
                base_ms = float(lap_start.total_seconds() * 1000.0)
                lap_num_out = int(lap["LapNumber"])

            t_sec = tel["Time"].dt.total_seconds().to_numpy(dtype=np.float64)
            t_sec = t_sec - t_sec[0]
            speed = pd.to_numeric(tel.get("Speed", 0), errors="coerce").interpolate().bfill().ffill().fillna(0).to_numpy(dtype=np.float64)
            rpm = pd.to_numeric(tel.get("RPM", 0), errors="coerce").interpolate().bfill().ffill().fillna(0).to_numpy(dtype=np.float64)
            throttle = pd.to_numeric(tel.get("Throttle", 0), errors="coerce").interpolate().bfill().ffill().fillna(0).to_numpy(dtype=np.float64)
            brake_raw = tel["Brake"].astype(float).fillna(0.0).to_numpy(dtype=np.float64) if "Brake" in tel.columns else np.zeros(len(t_sec))
            if brake_raw.size > 0 and brake_raw.max() <= 1.0:
                brake_raw *= 100.0
            gear = pd.to_numeric(tel.get("nGear", 1), errors="coerce").bfill().ffill().fillna(1).to_numpy(dtype=np.int64)
            drs = pd.to_numeric(tel.get("DRS", 0), errors="coerce").bfill().ffill().fillna(0).to_numpy(dtype=np.int64)
            pos_x = pd.to_numeric(tel.get("X", 0), errors="coerce").interpolate().bfill().ffill().fillna(0).to_numpy(dtype=np.float64) * 0.1
            pos_y = pd.to_numeric(tel.get("Y", 0), errors="coerce").interpolate().bfill().ffill().fillna(0).to_numpy(dtype=np.float64) * 0.1
            dist = pd.to_numeric(tel["Distance"], errors="coerce").interpolate().bfill().ffill().fillna(0).to_numpy(dtype=np.float64) if "Distance" in tel.columns else None

            lap_dur_s = float(lap["LapTime"].total_seconds())
            df = build_resampled_lap(
                t_sec=t_sec,
                speed_vals=speed,
                rpm_vals=rpm,
                throttle_vals=throttle,
                brake_vals=brake_raw,
                gear_vals=gear,
                drs_vals=drs,
                pos_t_sec=t_sec,
                pos_x_m=pos_x,
                pos_y_m=pos_y,
                car_id=car_id,
                lap_number=lap_num_out,
                base_timestamp_ms=base_ms,
                hz=args.hz,
                duration_override=lap_dur_s,
                distance_vals=dist,
            )
            if df is None or df.empty:
                continue

            car_frames.append(df)
            if sync_start:
                running_ms += lap_dur_s * 1000.0

        if car_frames:
            frames.extend(car_frames)
            exported_cars += 1
            print(f"  [ok] Car #{car_id:>2}: {len(car_frames)} lap(s), {sum(len(f) for f in car_frames):,} samples")

    return frames, exported_cars


# ---------------------------------------------------------------------------
# Source 2: OpenF1 API (free official F1 telemetry from 2023+, no login)
# ---------------------------------------------------------------------------

SESSION_ALIASES = {
    "FP1": "practice 1",
    "FP2": "practice 2",
    "FP3": "practice 3",
    "Q": "qualifying",
    "SQ": "sprint qualifying",
    "SS": "sprint shootout",
    "S": "sprint",
    "R": "race",
}


class OpenF1Client:
    def __init__(self, cache_dir: Path, min_interval_s: float = 0.42):
        self.cache_dir = cache_dir / "openf1"
        self.cache_dir.mkdir(parents=True, exist_ok=True)
        self.min_interval_s = min_interval_s
        self._last_req = 0.0

    def get(self, endpoint: str, query: str) -> Any:
        url = f"{OPENF1_BASE}/{endpoint}?{query}"
        key = hashlib.sha256(url.encode("utf-8")).hexdigest()[:24]
        cache_file = self.cache_dir / f"{endpoint}_{key}.json"
        if cache_file.exists():
            return json.loads(cache_file.read_text(encoding="utf-8"))

        for attempt in range(6):
            elapsed = time.monotonic() - self._last_req
            if elapsed < self.min_interval_s:
                time.sleep(self.min_interval_s - elapsed)
            self._last_req = time.monotonic()

            req = urllib.request.Request(url, headers={"User-Agent": "PitWall-Telemetry/1.0"})
            try:
                with urllib.request.urlopen(req, timeout=30) as resp:
                    body = resp.read().decode("utf-8")
                    data = json.loads(body)
                    cache_file.write_text(body, encoding="utf-8")
                    return data
            except urllib.error.HTTPError as exc:
                if exc.code == 429:
                    wait = min(15.0, 1.5 * (2**attempt))
                    print(f"  [openf1] rate-limited (429), retrying in {wait:.1f}s...")
                    time.sleep(wait)
                    continue
                if exc.code == 404:
                    return []
                raise
            except (urllib.error.URLError, TimeoutError):
                wait = min(10.0, 1.0 * (2**attempt))
                time.sleep(wait)

        raise RuntimeError(f"OpenF1 request failed after retries: {url}")


def parse_iso_utc(ts: str) -> datetime:
    dt = datetime.fromisoformat(ts.replace("Z", "+00:00"))
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=timezone.utc)
    return dt


def format_iso_query(dt: datetime) -> str:
    return dt.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%S")


def resolve_openf1_session(client: OpenF1Client, year: int, gp: str, session_code: str) -> dict[str, Any]:
    sessions = client.get("sessions", f"year={year}")
    if not sessions:
        raise RuntimeError(f"No OpenF1 sessions found for year {year}")

    gp_norm = normalize_text(gp)
    want_session = SESSION_ALIASES.get(session_code.upper(), normalize_text(session_code))

    matches = []
    for s in sessions:
        haystack = " ".join(
            normalize_text(str(s.get(k, "")))
            for k in ("location", "circuit_short_name", "country_name", "country_code")
        )
        if gp_norm in haystack or (gp_norm in ("interlagos", "sao paulo", "brazil", "brasil") and "interlagos" in haystack):
            if normalize_text(str(s.get("session_name", ""))) == want_session:
                matches.append(s)

    if not matches:
        # Looser fallback matching session_type (e.g. Qualifying / Race).
        for s in sessions:
            haystack = " ".join(
                normalize_text(str(s.get(k, "")))
                for k in ("location", "circuit_short_name", "country_name")
            )
            if gp_norm in haystack and want_session in normalize_text(str(s.get("session_name", ""))):
                matches.append(s)

    if not matches:
        raise RuntimeError(f"Could not find OpenF1 session matching year={year}, gp={gp!r}, session={session_code!r}")

    return matches[0]


def fetch_via_openf1(args: argparse.Namespace, cache_dir: Path, sync_start: bool) -> tuple[List[pd.DataFrame], int]:
    client = OpenF1Client(cache_dir)
    sess = resolve_openf1_session(client, args.year, args.gp, args.session)
    session_key = sess["session_key"]
    print(
        f"[PitWall OpenF1] Resolved session_key={session_key}: "
        f"{sess['year']} {sess['circuit_short_name']} ({sess['session_name']})"
    )

    all_laps = client.get("laps", f"session_key={session_key}")
    if not all_laps:
        raise RuntimeError(f"No laps returned by OpenF1 for session_key={session_key}")

    laps_df = pd.DataFrame(all_laps)
    laps_df = laps_df.dropna(subset=["driver_number", "lap_number", "date_start", "lap_duration"])
    if "is_pit_out_lap" in laps_df.columns:
        laps_df = laps_df[laps_df["is_pit_out_lap"] != True]  # noqa: E712
    laps_df["lap_duration"] = pd.to_numeric(laps_df["lap_duration"], errors="coerce")
    laps_df = laps_df[(laps_df["lap_duration"] >= 50.0) & (laps_df["lap_duration"] <= 160.0)]
    if args.start_lap > 0:
        laps_df = laps_df[laps_df["lap_number"] >= args.start_lap]

    # Pick competitive laps (exclude slow cool-down laps >115% of session fastest lap).
    fastest_lap = float(laps_df["lap_duration"].min())
    quick_laps = laps_df[laps_df["lap_duration"] <= fastest_lap * 1.15]
    if quick_laps["driver_number"].nunique() >= min(15, laps_df["driver_number"].nunique()):
        laps_df = quick_laps

    drivers = sorted(int(d) for d in laps_df["driver_number"].unique())[: args.max_cars]
    print(f"[PitWall OpenF1] Found {len(drivers)} drivers with clean timed laps; fetching telemetry at {args.hz}Hz...")

    frames: List[pd.DataFrame] = []
    exported_cars = 0

    for idx, car_id in enumerate(drivers):
        dlaps = laps_df[laps_df["driver_number"] == car_id].sort_values("lap_number").head(args.max_laps)
        if dlaps.empty:
            continue

        # Fetch driver telemetry once over the bounding window of selected laps (only 2 HTTP calls per driver).
        t_min = min(parse_iso_utc(ts) for ts in dlaps["date_start"]) - timedelta(seconds=2)
        t_max = max(
            parse_iso_utc(row["date_start"]) + timedelta(seconds=float(row["lap_duration"]) + 2.0)
            for _, row in dlaps.iterrows()
        )
        q_window = (
            f"session_key={session_key}&driver_number={car_id}"
            f"&date>={urllib.parse.quote(format_iso_query(t_min))}"
            f"&date<={urllib.parse.quote(format_iso_query(t_max))}"
        )

        car_rows = client.get("car_data", q_window)
        loc_rows = client.get("location", q_window)
        if not car_rows:
            print(f"  [warn] Car #{car_id:>2}: empty car_data")
            continue

        car_df = pd.DataFrame(car_rows)
        car_df["ts"] = pd.to_datetime(car_df["date"], format="ISO8601", utc=True)
        car_df = car_df.sort_values("ts")

        loc_df = pd.DataFrame(loc_rows) if loc_rows else pd.DataFrame()
        if not loc_df.empty:
            loc_df["ts"] = pd.to_datetime(loc_df["date"], format="ISO8601", utc=True)
            loc_df = loc_df.sort_values("ts")

        car_frames: List[pd.DataFrame] = []
        running_ms = float(idx * 250.0) if sync_start else 0.0

        for lap_seq, (_, lap) in enumerate(dlaps.iterrows(), start=1):
            lap_start_dt = parse_iso_utc(lap["date_start"])
            lap_dur_s = float(lap["lap_duration"])
            lap_end_dt = lap_start_dt + timedelta(seconds=lap_dur_s)

            # Include tiny +/-0.5s buffer for clean boundary interpolation.
            c_slice = car_df[
                (car_df["ts"] >= lap_start_dt - timedelta(milliseconds=500))
                & (car_df["ts"] <= lap_end_dt + timedelta(milliseconds=500))
            ]
            if len(c_slice) < 15:
                continue

            t_sec = (c_slice["ts"] - lap_start_dt).dt.total_seconds().to_numpy(dtype=np.float64)
            speed = pd.to_numeric(c_slice["speed"], errors="coerce").interpolate().bfill().ffill().fillna(0).to_numpy(dtype=np.float64)
            rpm = pd.to_numeric(c_slice["rpm"], errors="coerce").interpolate().bfill().ffill().fillna(0).to_numpy(dtype=np.float64)
            throttle = pd.to_numeric(c_slice["throttle"], errors="coerce").interpolate().bfill().ffill().fillna(0).to_numpy(dtype=np.float64)
            brake = pd.to_numeric(c_slice["brake"], errors="coerce").interpolate().bfill().ffill().fillna(0).to_numpy(dtype=np.float64)
            gear = pd.to_numeric(c_slice["n_gear"], errors="coerce").bfill().ffill().fillna(1).to_numpy(dtype=np.int64)
            drs = pd.to_numeric(c_slice["drs"], errors="coerce").bfill().ffill().fillna(0).to_numpy(dtype=np.int64)

            if not loc_df.empty:
                l_slice = loc_df[
                    (loc_df["ts"] >= lap_start_dt - timedelta(milliseconds=500))
                    & (loc_df["ts"] <= lap_end_dt + timedelta(milliseconds=500))
                ]
            else:
                l_slice = pd.DataFrame()

            if len(l_slice) >= 10:
                pos_t = (l_slice["ts"] - lap_start_dt).dt.total_seconds().to_numpy(dtype=np.float64)
                pos_x = pd.to_numeric(l_slice["x"], errors="coerce").interpolate().bfill().ffill().fillna(0).to_numpy(dtype=np.float64) * 0.1
                pos_y = pd.to_numeric(l_slice["y"], errors="coerce").interpolate().bfill().ffill().fillna(0).to_numpy(dtype=np.float64) * 0.1
            else:
                pos_t = np.array([], dtype=np.float64)
                pos_x = np.array([], dtype=np.float64)
                pos_y = np.array([], dtype=np.float64)

            if sync_start:
                base_ms = running_ms
                lap_num_out = lap_seq
            else:
                base_ms = lap_start_dt.timestamp() * 1000.0
                lap_num_out = int(lap["lap_number"])

            df = build_resampled_lap(
                t_sec=t_sec,
                speed_vals=speed,
                rpm_vals=rpm,
                throttle_vals=throttle,
                brake_vals=brake,
                gear_vals=gear,
                drs_vals=drs,
                pos_t_sec=pos_t,
                pos_x_m=pos_x,
                pos_y_m=pos_y,
                car_id=car_id,
                lap_number=lap_num_out,
                base_timestamp_ms=base_ms,
                hz=args.hz,
                duration_override=lap_dur_s,
            )
            if df is None or df.empty:
                continue

            car_frames.append(df)
            if sync_start:
                running_ms += lap_dur_s * 1000.0

        if car_frames:
            frames.extend(car_frames)
            exported_cars += 1
            print(f"  [ok] Car #{car_id:>2}: {len(car_frames)} lap(s), {sum(len(f) for f in car_frames):,} samples")

    return frames, exported_cars


def main() -> int:
    parser = argparse.ArgumentParser(description="Export real F1 session telemetry for PitWall (FastF1 / OpenF1)")
    parser.add_argument("--source", choices=["auto", "fastf1", "openf1"], default="auto",
                        help="Telemetry source (default: auto -> FastF1 if F1 credentials set, else OpenF1)")
    parser.add_argument("--year", type=int, default=2023, help="F1 season year (default: 2023)")
    parser.add_argument("--gp", type=str, default="Sao Paulo", help="Grand Prix name (default: 'Sao Paulo')")
    parser.add_argument("--session", type=str, default="Q", help="Session type: FP1, FP2, FP3, Q, SQ, S, R (default: Q)")
    parser.add_argument("--hz", type=int, default=60, help="Target resampling frequency in Hz (default: 60)")
    parser.add_argument("--max-cars", type=int, default=20, help="Maximum number of cars to export (default: 20)")
    parser.add_argument("--max-laps", type=int, default=2, help="Maximum timed laps per car (default: 2)")
    parser.add_argument("--start-lap", type=int, default=0, help="Optional minimum lap number filter")
    parser.add_argument("--sync-start", action=argparse.BooleanOptionalAction, default=None,
                        help="Align cars to start concurrently at t=0 (defaults to True for Qualifying, False for Race)")
    parser.add_argument("--cache-dir", type=str, default=os.environ.get("FASTF1_CACHE_DIR", "/cache"),
                        help="Local cache directory")
    parser.add_argument("--output", type=str, default="/data/interlagos_2023_q_60hz.csv",
                        help="Output path (.csv or .parquet)")
    args = parser.parse_args()

    cache_dir = Path(args.cache_dir)
    cache_dir.mkdir(parents=True, exist_ok=True)

    sync_start = args.sync_start
    if sync_start is None:
        sync_start = args.session.upper() != "R"

    has_f1_creds = bool(os.environ.get("F1_USERNAME") and os.environ.get("F1_PASSWORD"))
    source = args.source
    if source == "auto":
        source = "fastf1" if has_f1_creds else "openf1"
        if source == "openf1":
            print("[PitWall] F1_USERNAME/F1_PASSWORD not set; using OpenF1 (free official F1 telemetry, no auth required).")

    if source == "fastf1":
        frames, exported_cars = fetch_via_fastf1(args, cache_dir, sync_start)
    else:
        frames, exported_cars = fetch_via_openf1(args, cache_dir, sync_start)

    if not frames:
        print("[PitWall] ERROR: No valid telemetry frames exported.", file=sys.stderr)
        return 1

    combined = pd.concat(frames, ignore_index=True)

    min_ts = combined["session_timestamp_ms"].min()
    combined["session_timestamp_ms"] = (combined["session_timestamp_ms"] - min_ts).astype(np.uint64)
    combined = combined.sort_values(["session_timestamp_ms", "car_id"], kind="mergesort")[COLUMNS]

    out_path = Path(args.output)
    out_path.parent.mkdir(parents=True, exist_ok=True)

    if out_path.suffix.lower() == ".parquet":
        combined.to_parquet(out_path, index=False)
    else:
        combined.to_csv(out_path, index=False)

    duration_s = float(combined["session_timestamp_ms"].max()) / 1000.0
    print(
        f"[PitWall] Done! Exported {len(combined):,} packets "
        f"({exported_cars} cars, {duration_s:.1f}s @ {args.hz}Hz) -> {out_path}"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
