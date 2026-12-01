import React, { useMemo } from "react";
import { formatDeltaSeconds, formatLapTime, getDriverInfo } from "../drivers";
import type { CarTelemetryState, ReferenceLapSummary } from "../types";

interface TimingTowerProps {
  cars: CarTelemetryState[];
  selectedCarId: number | null;
  referenceLap: ReferenceLapSummary | null;
  onSelectCar: (carId: number) => void;
}

export const TimingTower: React.FC<TimingTowerProps> = ({
  cars,
  selectedCarId,
  referenceLap,
  onSelectCar,
}) => {
  const sorted = useMemo(() => {
    return [...cars].sort((a, b) => {
      const aHasBest = a.best_lap_ms > 0;
      const bHasBest = b.best_lap_ms > 0;
      if (aHasBest && bHasBest) return a.best_lap_ms - b.best_lap_ms;
      if (aHasBest) return -1;
      if (bHasBest) return 1;
      if (a.lap_number !== b.lap_number) return b.lap_number - a.lap_number;
      return b.lap_distance_meters - a.lap_distance_meters;
    });
  }, [cars]);

  return (
    <div className="pw-panel pw-tower-panel">
      <div className="pw-panel-header">
        <span className="pw-panel-title">LIVE TIMING TOWER</span>
        <span className="pw-badge">{cars.length} CARS</span>
      </div>
      <div className="pw-tower-head">
        <span>POS</span>
        <span>DRIVER</span>
        <span className="num">LAP</span>
        <span className="num">KM/H</span>
        <span className="num">BEST</span>
        <span className="num">DELTA</span>
      </div>
      <div className="pw-tower-list">
        {sorted.map((car, idx) => {
          const info = getDriverInfo(car.car_id);
          const isSelected = car.car_id === selectedCarId;
          const isRefCar = referenceLap?.car_id === car.car_id;
          const deltaClass = !car.has_delta
            ? "muted"
            : car.live_delta_ms <= 0
              ? "fast"
              : "slow";

          return (
            <button
              key={car.car_id}
              type="button"
              onClick={() => onSelectCar(car.car_id)}
              className={`pw-tower-row ${isSelected ? "selected" : ""}`}
            >
              <span className="pw-pos num">{idx + 1}</span>
              <span className="pw-drv">
                <i className="pw-team-bar" style={{ backgroundColor: info.color }} />
                <span className="pw-drv-code">{info.code}</span>
                <span className="pw-drv-num">#{car.car_id}</span>
              </span>
              <span className="num muted">L{car.lap_number}</span>
              <span className="num">{Math.round(car.speed_kmh)}</span>
              <span className={`num ${isRefCar ? "purple" : ""}`}>
                {formatLapTime(car.best_lap_ms)}
              </span>
              <span className={`num ${deltaClass}`}>
                {formatDeltaSeconds(car.live_delta_ms, car.has_delta)}
              </span>
            </button>
          );
        })}
        {sorted.length === 0 && (
          <div className="pw-empty-note">Aguardando pacotes no Track Engine...</div>
        )}
      </div>
    </div>
  );
};
