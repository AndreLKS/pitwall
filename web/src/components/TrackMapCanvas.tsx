import React, { useEffect, useRef } from "react";
import { getDriverInfo } from "../drivers";
import type { CarTelemetryState, TrackPoint } from "../types";

interface TrackMapCanvasProps {
  outline: TrackPoint[];
  cars: CarTelemetryState[];
  selectedCarId: number | null;
  onSelectCar: (carId: number) => void;
  sessionId: string;
  trackLengthM: number;
}

interface ScreenCar {
  carId: number;
  sx: number;
  sy: number;
}

export const TrackMapCanvas: React.FC<TrackMapCanvasProps> = ({
  outline,
  cars,
  selectedCarId,
  onSelectCar,
  sessionId,
  trackLengthM,
}) => {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const screenCarsRef = useRef<ScreenCar[]>([]);
  const sizeRef = useRef<{ w: number; h: number }>({ w: 600, h: 380 });

  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const ro = new ResizeObserver((entries) => {
      for (const entry of entries) {
        const { width, height } = entry.contentRect;
        if (width > 20 && height > 20) {
          sizeRef.current = { w: width, h: height };
        }
      }
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const ctx = canvas.getContext("2d");
    if (!ctx) return;

    const { w, h } = sizeRef.current;
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    if (canvas.width !== Math.round(w * dpr) || canvas.height !== Math.round(h * dpr)) {
      canvas.width = Math.round(w * dpr);
      canvas.height = Math.round(h * dpr);
    }

    ctx.save();
    ctx.scale(dpr, dpr);

    // Clear with deep obsidian backdrop.
    ctx.fillStyle = "#0b0f18";
    ctx.fillRect(0, 0, w, h);

    // Subtle engineering coordinate grid.
    ctx.strokeStyle = "rgba(148, 163, 184, 0.05)";
    ctx.lineWidth = 1;
    const gridStep = 36;
    ctx.beginPath();
    for (let x = gridStep; x < w; x += gridStep) {
      ctx.moveTo(x, 0);
      ctx.lineTo(x, h);
    }
    for (let y = gridStep; y < h; y += gridStep) {
      ctx.moveTo(0, y);
      ctx.lineTo(w, y);
    }
    ctx.stroke();

    // Compute world bounding box from outline or active car coordinates.
    const validCars = cars.filter((c) => c.pos_x !== 0 || c.pos_y !== 0);
    const pts: Array<{ x: number; y: number }> =
      outline.length >= 10
        ? outline.map((p) => ({ x: p.pos_x, y: p.pos_y }))
        : validCars.map((c) => ({ x: c.pos_x, y: c.pos_y }));

    if (pts.length === 0) {
      ctx.fillStyle = "#64748b";
      ctx.font = "500 13px 'JetBrains Mono', monospace";
      ctx.textAlign = "center";
      ctx.fillText("WAITING FOR TELEMETRY STREAM (UDP :20777)...", w / 2, h / 2);
      ctx.restore();
      return;
    }

    let minX = Infinity;
    let maxX = -Infinity;
    let minY = Infinity;
    let maxY = -Infinity;
    for (const p of pts) {
      if (p.x < minX) minX = p.x;
      if (p.x > maxX) maxX = p.x;
      if (p.y < minY) minY = p.y;
      if (p.y > maxY) maxY = p.y;
    }

    const spanX = Math.max(maxX - minX, 50);
    const spanY = Math.max(maxY - minY, 50);
    const pad = 34;
    const scale = Math.min((w - pad * 2) / spanX, (h - pad * 2) / spanY);
    const offsetX = (w - spanX * scale) / 2;
    const offsetY = (h - spanY * scale) / 2;

    const toScreen = (wx: number, wy: number): [number, number] => [
      offsetX + (wx - minX) * scale,
      h - (offsetY + (wy - minY) * scale), // North-up Y inversion
    ];

    // Draw 2D circuit ribbon if track outline is available.
    if (outline.length >= 10) {
      const tracePath = () => {
        ctx.beginPath();
        const [x0, y0] = toScreen(outline[0].pos_x, outline[0].pos_y);
        ctx.moveTo(x0, y0);
        for (let i = 1; i < outline.length; i++) {
          const [sx, sy] = toScreen(outline[i].pos_x, outline[i].pos_y);
          ctx.lineTo(sx, sy);
        }
        ctx.closePath();
      };

      // Outer curb glow.
      tracePath();
      ctx.strokeStyle = "rgba(56, 189, 248, 0.12)";
      ctx.lineWidth = 18;
      ctx.lineJoin = "round";
      ctx.lineCap = "round";
      ctx.stroke();

      // Asphalt surface.
      tracePath();
      ctx.strokeStyle = "#1e293b";
      ctx.lineWidth = 11;
      ctx.stroke();

      // Sector-tinted racing centerline (S1 / S2 / S3).
      const sectorColors = ["#f43f5e", "#38bdf8", "#f59e0b"];
      const s1End = trackLengthM / 3;
      const s2End = (2 * trackLengthM) / 3;

      for (let s = 0; s < 3; s++) {
        ctx.beginPath();
        let started = false;
        for (let i = 0; i < outline.length; i++) {
          const d = outline[i].distance_m;
          const inSector =
            (s === 0 && d <= s1End) ||
            (s === 1 && d >= s1End - 20 && d <= s2End) ||
            (s === 2 && d >= s2End - 20);
          if (!inSector) continue;
          const [sx, sy] = toScreen(outline[i].pos_x, outline[i].pos_y);
          if (!started) {
            ctx.moveTo(sx, sy);
            started = true;
          } else {
            ctx.lineTo(sx, sy);
          }
        }
        ctx.strokeStyle = sectorColors[s];
        ctx.globalAlpha = 0.55;
        ctx.lineWidth = 2.2;
        ctx.stroke();
        ctx.globalAlpha = 1;
      }

      // Start / Finish line marker.
      const [sfx, sfy] = toScreen(outline[0].pos_x, outline[0].pos_y);
      const [nx, ny] = toScreen(outline[1].pos_x, outline[1].pos_y);
      const angle = Math.atan2(ny - sfy, nx - sfx) + Math.PI / 2;
      ctx.save();
      ctx.translate(sfx, sfy);
      ctx.rotate(angle);
      ctx.strokeStyle = "#f8fafc";
      ctx.lineWidth = 3;
      ctx.beginPath();
      ctx.moveTo(-9, 0);
      ctx.lineTo(9, 0);
      ctx.stroke();
      ctx.restore();

      ctx.fillStyle = "#e2e8f0";
      ctx.font = "700 9px 'JetBrains Mono', monospace";
      ctx.textAlign = "left";
      ctx.fillText("S/F", sfx + 10, sfy - 6);
    }

    // Draw all cars (selected car drawn last so it sits on top).
    const orderedCars = [...validCars].sort((a, b) => {
      if (a.car_id === selectedCarId) return 1;
      if (b.car_id === selectedCarId) return -1;
      return a.car_id - b.car_id;
    });

    const hitList: ScreenCar[] = [];

    for (const car of orderedCars) {
      const [sx, sy] = toScreen(car.pos_x, car.pos_y);
      hitList.push({ carId: car.car_id, sx, sy });
      const info = getDriverInfo(car.car_id);
      const isSelected = car.car_id === selectedCarId;

      if (isSelected) {
        // Focus halo ring.
        ctx.beginPath();
        ctx.arc(sx, sy, 13, 0, Math.PI * 2);
        ctx.fillStyle = `${info.color}33`;
        ctx.fill();
        ctx.strokeStyle = info.color;
        ctx.lineWidth = 1.8;
        ctx.stroke();
      }

      ctx.beginPath();
      ctx.arc(sx, sy, isSelected ? 6.5 : 4.5, 0, Math.PI * 2);
      ctx.fillStyle = info.color;
      ctx.fill();
      ctx.strokeStyle = isSelected ? "#ffffff" : "#0b0f18";
      ctx.lineWidth = isSelected ? 2 : 1.2;
      ctx.stroke();

      // Label tag for selected car + compact code for others.
      ctx.font = isSelected
        ? "700 11px 'JetBrains Mono', monospace"
        : "600 9px 'JetBrains Mono', monospace";
      const label = isSelected ? `${info.code} #${car.car_id}` : info.code;
      const metrics = ctx.measureText(label);
      const lx = sx + (isSelected ? 11 : 7);
      const ly = sy - (isSelected ? 8 : 5);

      if (isSelected) {
        ctx.fillStyle = "rgba(9, 12, 18, 0.9)";
        ctx.strokeStyle = info.color;
        ctx.lineWidth = 1;
        ctx.beginPath();
        ctx.roundRect(lx - 4, ly - 10, metrics.width + 8, 15, 3);
        ctx.fill();
        ctx.stroke();
        ctx.fillStyle = "#ffffff";
      } else {
        ctx.fillStyle = "rgba(226, 232, 240, 0.72)";
      }
      ctx.textAlign = "left";
      ctx.fillText(label, lx, ly + 1);
    }

    screenCarsRef.current = hitList;
    ctx.restore();
  }, [outline, cars, selectedCarId, trackLengthM]);

  const handleClick = (e: React.MouseEvent<HTMLCanvasElement>) => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const rect = canvas.getBoundingClientRect();
    const cx = e.clientX - rect.left;
    const cy = e.clientY - rect.top;

    let closestId: number | null = null;
    let closestDist = 24;
    for (const sc of screenCarsRef.current) {
      const d = Math.hypot(sc.sx - cx, sc.sy - cy);
      if (d < closestDist) {
        closestDist = d;
        closestId = sc.carId;
      }
    }
    if (closestId !== null) {
      onSelectCar(closestId);
    }
  };

  return (
    <div className="pw-panel pw-track-panel">
      <div className="pw-panel-header">
        <div>
          <span className="pw-panel-title">LIVE TRACK MAP 2D</span>
          <span className="pw-panel-sub">
            {sessionId.toUpperCase()} • {Math.round(trackLengthM)}m
          </span>
        </div>
        <div className="pw-sector-legend">
          <span><i style={{ background: "#f43f5e" }} />S1</span>
          <span><i style={{ background: "#38bdf8" }} />S2</span>
          <span><i style={{ background: "#f59e0b" }} />S3</span>
        </div>
      </div>
      <div className="pw-track-canvas-wrap" ref={containerRef}>
        <canvas
          ref={canvasRef}
          onClick={handleClick}
          className="pw-track-canvas"
          title="Clique em qualquer carro para focar na telemetria"
        />
      </div>
    </div>
  );
};
