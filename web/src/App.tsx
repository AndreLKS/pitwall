import React, { useMemo } from "react";
import { DistanceTelemetryCharts } from "./components/DistanceTelemetryCharts";
import { LiveCockpitPanel } from "./components/LiveCockpitPanel";
import { TimingTower } from "./components/TimingTower";
import { TrackMapCanvas } from "./components/TrackMapCanvas";
import { formatLapTime, getDriverInfo } from "./drivers";
import { usePitWallTelemetry } from "./hooks/usePitWallTelemetry";

export const App: React.FC = () => {
  const telemetry = usePitWallTelemetry();

  const selectedCar = useMemo(() => {
    if (telemetry.selectedCarId === null) return null;
    return telemetry.cars.find((c) => c.car_id === telemetry.selectedCarId) ?? null;
  }, [telemetry.cars, telemetry.selectedCarId]);

  const refDriver = telemetry.referenceLap ? getDriverInfo(telemetry.referenceLap.car_id) : null;

  return (
    <div className="pw-root">
      {/* Top Pit Wall Command Bar */}
      <header className="pw-topbar">
        <div className="pw-brand">
          <span className="pw-brand-mark" />
          <strong>PITWALL</strong>
          <span className="pw-brand-tag">REAL-TIME TELEMETRY</span>
        </div>

        <div className="pw-session-pills">
          <div className={`pw-status-pill ${telemetry.status}`}>
            <i />
            <span>
              {telemetry.status === "live"
                ? telemetry.uiHz > 0
                  ? `LIVE • ${telemetry.uiHz} Hz`
                  : "CONNECTED • IDLE"
                : telemetry.status.toUpperCase()}
            </span>
          </div>

          <div className="pw-info-pill">
            <span>SESSION</span>
            <strong className="num">{telemetry.sessionId.toUpperCase()}</strong>
          </div>

          <div className="pw-info-pill ref">
            <span>REF LAP</span>
            <strong className="num">
              {telemetry.referenceLap && refDriver
                ? `${refDriver.code} #${telemetry.referenceLap.car_id} • ${formatLapTime(
                    telemetry.referenceLap.lap_time_ms
                  )}`
                : "AWAITING LAP 1"}
            </strong>
          </div>

          {telemetry.lastServerLatencyMs !== null && (
            <div className="pw-info-pill">
              <span>WS LAG</span>
              <strong className="num">{telemetry.lastServerLatencyMs} ms</strong>
            </div>
          )}
        </div>

        <div className="pw-top-links">
          <a href="http://localhost:3000" target="_blank" rel="noreferrer">
            Grafana
          </a>
          <a href="http://localhost:9000" target="_blank" rel="noreferrer">
            QuestDB
          </a>
        </div>
      </header>

      {/* Main Pit Wall Engineering Grid */}
      <main className="pw-layout">
        <aside className="pw-left-col">
          <TimingTower
            cars={telemetry.cars}
            selectedCarId={telemetry.selectedCarId}
            referenceLap={telemetry.referenceLap}
            onSelectCar={telemetry.selectCar}
          />
        </aside>

        <section className="pw-right-col">
          <div className="pw-upper-row">
            <TrackMapCanvas
              outline={telemetry.trackOutline}
              cars={telemetry.cars}
              selectedCarId={telemetry.selectedCarId}
              onSelectCar={telemetry.selectCar}
              sessionId={telemetry.sessionId}
              trackLengthM={telemetry.trackLengthM}
            />
            <LiveCockpitPanel car={selectedCar} referenceLap={telemetry.referenceLap} />
          </div>

          <div className="pw-lower-row">
            <DistanceTelemetryCharts
              selectedCar={selectedCar}
              currentTrace={telemetry.selectedCarTrace}
              referenceTrace={telemetry.referenceTrace}
              referenceLap={telemetry.referenceLap}
              trackLengthM={telemetry.trackLengthM}
            />
          </div>
        </section>
      </main>
    </div>
  );
};
