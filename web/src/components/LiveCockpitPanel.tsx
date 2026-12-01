import React, { useState } from "react";
import { formatDeltaSeconds, formatGear, formatLapTime, getDriverInfo } from "../drivers";
import type { CarTelemetryState, ReferenceLapSummary } from "../types";

interface LiveCockpitPanelProps {
  car: CarTelemetryState | null;
  referenceLap: ReferenceLapSummary | null;
}

function tireHeatColor(tempC: number): { bg: string; border: string; tag: string } {
  if (tempC < 82) return { bg: "rgba(56, 189, 248, 0.25)", border: "#38bdf8", tag: "COLD" };
  if (tempC < 90) return { bg: "rgba(45, 212, 191, 0.25)", border: "#2dd4bf", tag: "WARM" };
  if (tempC <= 100) return { bg: "rgba(34, 197, 94, 0.28)", border: "#22c55e", tag: "OPT" };
  if (tempC <= 108) return { bg: "rgba(245, 158, 11, 0.30)", border: "#f59e0b", tag: "HOT" };
  return { bg: "rgba(239, 68, 68, 0.34)", border: "#ef4444", tag: "OVER" };
}

export const LiveCockpitPanel: React.FC<LiveCockpitPanelProps> = ({ car, referenceLap }) => {
  const [deltaMode, setDeltaMode] = useState<"session" | "personal">("session");

  if (!car) {
    return (
      <div className="pw-panel pw-cockpit-panel">
        <div className="pw-panel-header">
          <span className="pw-panel-title">LIVE DELTA & CAR TELEMETRY</span>
        </div>
        <div className="pw-empty-note">Selecione um carro ou aguarde o stream de telemetria...</div>
      </div>
    );
  }

  const driver = getDriverInfo(car.car_id);
  const refDriver = referenceLap ? getDriverInfo(referenceLap.car_id) : null;

  const usePersonal = deltaMode === "personal" && car.has_personal_delta;
  const activeHasDelta = usePersonal ? car.has_personal_delta : car.has_delta;
  const activeDeltaMs = usePersonal ? car.personal_delta_ms : car.live_delta_ms;
  const deltaTone = !activeHasDelta ? "neutral" : activeDeltaMs <= 0 ? "fast" : "slow";

  // Clamp delta bar to +/- 1500ms.
  const barFrac = activeHasDelta ? Math.min(1, Math.abs(activeDeltaMs) / 1500) : 0;

  // 15-LED F1 shift lights spanning 6,000 -> 12,200 RPM.
  const ledCount = 15;
  const rpmRatio = Math.max(0, Math.min(1, (car.rpm - 6000) / 6200));
  const litLeds = Math.round(rpmRatio * ledCount);

  const steerDeg = Math.max(-135, Math.min(135, (car.steering_angle * 180) / Math.PI));

  const tires = [
    { key: "FL", temp: car.tire_temp_fl },
    { key: "FR", temp: car.tire_temp_fr },
    { key: "RL", temp: car.tire_temp_rl },
    { key: "RR", temp: car.tire_temp_rr },
  ];

  return (
    <div className="pw-panel pw-cockpit-panel">
      <div className="pw-panel-header">
        <div className="pw-driver-title">
          <i className="pw-team-pill" style={{ backgroundColor: driver.color }} />
          <span className="pw-panel-title">
            {driver.code} #{car.car_id}
          </span>
          <span className="pw-panel-sub">
            {driver.name} • {driver.team}
          </span>
        </div>
        <div className="pw-cockpit-badges">
          <span className={`pw-drs-badge ${car.drs ? "active" : ""}`}>DRS</span>
          <span className="pw-badge num">
            LAP {car.lap_number} • {Math.round(car.lap_distance_meters)}m
          </span>
        </div>
      </div>

      {/* Section 1: Live Delta Time */}
      <div className={`pw-delta-card ${deltaTone}`}>
        <div className="pw-delta-top">
          <span className="pw-delta-label">
            LIVE DELTA{" "}
            {usePersonal
              ? "(VS PERSONAL BEST)"
              : refDriver
                ? `(VS REF ${refDriver.code} #${referenceLap?.car_id})`
                : "(WAITING REF LAP)"}
          </span>
          <div className="pw-delta-toggle">
            <button
              type="button"
              className={deltaMode === "session" ? "active" : ""}
              onClick={() => setDeltaMode("session")}
            >
              SESSION
            </button>
            <button
              type="button"
              className={deltaMode === "personal" ? "active" : ""}
              onClick={() => setDeltaMode("personal")}
            >
              PB
            </button>
          </div>
        </div>

        <div className="pw-delta-main">
          <span className="pw-delta-value num">
            {formatDeltaSeconds(activeDeltaMs, activeHasDelta)}
            <small>s</small>
          </span>
          <div className="pw-delta-times num">
            <div>
              <span>ELAPSED</span>
              <strong>{formatLapTime(car.lap_elapsed_ms)}</strong>
            </div>
            <div>
              <span>LAST</span>
              <strong>{formatLapTime(car.last_lap_ms)}</strong>
            </div>
            <div>
              <span>BEST</span>
              <strong>{formatLapTime(car.best_lap_ms)}</strong>
            </div>
          </div>
        </div>

        <div className="pw-delta-bar-track">
          <div className="pw-delta-bar-half left">
            {activeHasDelta && activeDeltaMs <= 0 && (
              <div className="pw-delta-bar-fill fast" style={{ width: `${barFrac * 100}%` }} />
            )}
          </div>
          <div className="pw-delta-bar-center" />
          <div className="pw-delta-bar-half right">
            {activeHasDelta && activeDeltaMs > 0 && (
              <div className="pw-delta-bar-fill slow" style={{ width: `${barFrac * 100}%` }} />
            )}
          </div>
        </div>
      </div>

      {/* Section 2: Gear / Shift-Lights / Speed / Pedals / Steering + Tire Heatmap */}
      <div className="pw-cockpit-grid">
        <div className="pw-telemetry-cluster">
          <div className="pw-shift-lights" aria-label="RPM Shift Lights">
            {Array.from({ length: ledCount }).map((_, i) => {
              const colorClass = i < 5 ? "g" : i < 10 ? "r" : "p";
              return <span key={i} className={`pw-led ${colorClass} ${i < litLeds ? "on" : ""}`} />;
            })}
          </div>

          <div className="pw-cluster-body">
            <div className="pw-gear-box">
              <span className="pw-mini-label">GEAR</span>
              <span className="pw-gear-val num">{formatGear(car.gear)}</span>
            </div>

            <div className="pw-speed-rpm">
              <div>
                <span className="pw-mini-label">SPEED</span>
                <div className="pw-big-num num">
                  {Math.round(car.speed_kmh)} <small>km/h</small>
                </div>
              </div>
              <div>
                <span className="pw-mini-label">ENGINE</span>
                <div className="pw-med-num num">
                  {car.rpm.toLocaleString("en-US")} <small>rpm</small>
                </div>
              </div>
            </div>

            <div className="pw-pedals">
              <div className="pw-pedal-col">
                <div className="pw-pedal-track">
                  <div className="pw-pedal-fill thr" style={{ height: `${car.throttle}%` }} />
                </div>
                <span className="pw-mini-label">THR</span>
                <span className="pw-pedal-pct num">{car.throttle}</span>
              </div>
              <div className="pw-pedal-col">
                <div className="pw-pedal-track">
                  <div className="pw-pedal-fill brk" style={{ height: `${car.brake}%` }} />
                </div>
                <span className="pw-mini-label">BRK</span>
                <span className="pw-pedal-pct num">{car.brake}</span>
              </div>
            </div>

            <div className="pw-steer-wrap">
              <svg
                viewBox="0 0 64 64"
                className="pw-steer-svg"
                style={{ transform: `rotate(${steerDeg}deg)` }}
              >
                <circle cx="32" cy="32" r="24" fill="none" stroke="#334155" strokeWidth="6" />
                <line x1="32" y1="8" x2="32" y2="16" stroke="#f59e0b" strokeWidth="4" strokeLinecap="round" />
                <line x1="12" y1="32" x2="52" y2="32" stroke="#475569" strokeWidth="5" strokeLinecap="round" />
                <line x1="32" y1="32" x2="32" y2="52" stroke="#475569" strokeWidth="5" strokeLinecap="round" />
                <circle cx="32" cy="32" r="6" fill="#0f172a" stroke="#94a3b8" strokeWidth="2" />
              </svg>
              <span className="pw-mini-label num">{steerDeg.toFixed(0)}°</span>
            </div>
          </div>
        </div>

        {/* 4-Tire Thermal Heatmap (RF-12) */}
        <div className="pw-tires-box">
          <div className="pw-tires-title">
            <span>TIRE TEMPS (°C)</span>
            <span className="pw-mini-label">OPT 90–100°</span>
          </div>
          <div className="pw-tires-layout">
            {tires.slice(0, 2).map((t) => {
              const heat = tireHeatColor(t.temp);
              return (
                <div
                  key={t.key}
                  className="pw-tire-cell"
                  style={{ background: heat.bg, borderColor: heat.border }}
                >
                  <span className="pw-tire-pos">{t.key}</span>
                  <strong className="num">{t.temp.toFixed(1)}°</strong>
                  <span className="pw-tire-tag" style={{ color: heat.border }}>
                    {heat.tag}
                  </span>
                </div>
              );
            })}

            <div className="pw-chassis-mid">
              <svg viewBox="0 0 80 44" className="pw-chassis-svg">
                <path
                  d="M40 2 L48 12 L52 38 L28 38 L32 12 Z"
                  fill="#172033"
                  stroke="#334155"
                  strokeWidth="1.5"
                />
                <line x1="8" y1="14" x2="72" y2="14" stroke="#334155" strokeWidth="2" />
                <line x1="10" y1="32" x2="70" y2="32" stroke="#334155" strokeWidth="2" />
                <circle cx="40" cy="22" r="4" fill={driver.color} />
              </svg>
            </div>

            {tires.slice(2, 4).map((t) => {
              const heat = tireHeatColor(t.temp);
              return (
                <div
                  key={t.key}
                  className="pw-tire-cell"
                  style={{ background: heat.bg, borderColor: heat.border }}
                >
                  <span className="pw-tire-pos">{t.key}</span>
                  <strong className="num">{t.temp.toFixed(1)}°</strong>
                  <span className="pw-tire-tag" style={{ color: heat.border }}>
                    {heat.tag}
                  </span>
                </div>
              );
            })}
          </div>
        </div>
      </div>
    </div>
  );
};
