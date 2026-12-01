import React, { useEffect, useMemo, useRef } from "react";
import * as echarts from "echarts";
import { formatLapTime, getDriverInfo } from "../drivers";
import type { CarTelemetryState, DistanceBucket, ReferenceLapSummary } from "../types";

interface DistanceTelemetryChartsProps {
  selectedCar: CarTelemetryState | null;
  currentTrace: DistanceBucket[];
  referenceTrace: DistanceBucket[];
  referenceLap: ReferenceLapSummary | null;
  trackLengthM: number;
}

export const DistanceTelemetryCharts: React.FC<DistanceTelemetryChartsProps> = ({
  selectedCar,
  currentTrace,
  referenceTrace,
  referenceLap,
  trackLengthM,
}) => {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const chartRef = useRef<echarts.ECharts | null>(null);

  const driver = selectedCar ? getDriverInfo(selectedCar.car_id) : null;
  const refDriver = referenceLap ? getDriverInfo(referenceLap.car_id) : null;

  // Pre-compute Reference Lap series only when referenceTrace changes.
  const refSeries = useMemo(() => {
    const speed: [number, number][] = [];
    const throttle: [number, number][] = [];
    const brake: [number, number][] = [];
    for (const b of referenceTrace) {
      speed.push([b.distance_m, b.speed_kmh]);
      throttle.push([b.distance_m, b.throttle]);
      brake.push([b.distance_m, b.brake]);
    }
    return { speed, throttle, brake };
  }, [referenceTrace]);

  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;

    const chart = echarts.init(el, undefined, { renderer: "canvas" });
    chartRef.current = chart;

    const ro = new ResizeObserver(() => {
      chart.resize();
    });
    ro.observe(el);

    return () => {
      ro.disconnect();
      chart.dispose();
      chartRef.current = null;
    };
  }, []);

  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;

    const curSpeed: [number, number][] = [];
    const curThrottle: [number, number][] = [];
    const curBrake: [number, number][] = [];
    for (const b of currentTrace) {
      curSpeed.push([b.distance_m, b.speed_kmh]);
      curThrottle.push([b.distance_m, b.throttle]);
      curBrake.push([b.distance_m, b.brake]);
    }

    const xMax = Math.max(
      Math.ceil(trackLengthM / 100) * 100,
      referenceLap ? Math.ceil(referenceLap.max_distance_m / 100) * 100 : 4300
    );
    const carColor = driver?.color ?? "#38bdf8";
    const curDist = selectedCar?.lap_distance_meters ?? null;

    const cursorLine =
      curDist !== null
        ? {
            silent: true,
            symbol: ["none", "none"],
            animation: false,
            lineStyle: { color: "rgba(248, 250, 252, 0.45)", width: 1, type: "dashed" as const },
            label: { show: false },
            data: [{ xAxis: curDist }],
          }
        : undefined;

    const option: echarts.EChartsOption = {
      animation: false,
      backgroundColor: "transparent",
      tooltip: {
        trigger: "axis",
        backgroundColor: "rgba(9, 12, 18, 0.94)",
        borderColor: "#1e293b",
        borderWidth: 1,
        textStyle: {
          color: "#e2e8f0",
          fontFamily: "'JetBrains Mono', monospace",
          fontSize: 11,
        },
        axisPointer: {
          type: "line",
          lineStyle: { color: "#94a3b8", width: 1, type: "dashed" },
        },
      },
      axisPointer: {
        link: [{ xAxisIndex: "all" }],
      },
      grid: [
        { left: 54, right: 18, top: 18, height: "41%" },
        { left: 54, right: 18, top: "63%", height: "14%" },
        { left: 54, right: 18, top: "81%", height: "14%" },
      ],
      xAxis: [
        {
          type: "value",
          gridIndex: 0,
          min: 0,
          max: xMax,
          axisLine: { lineStyle: { color: "#1e293b" } },
          axisLabel: { show: false },
          axisTick: { show: false },
          splitLine: { lineStyle: { color: "rgba(148, 163, 184, 0.08)" } },
        },
        {
          type: "value",
          gridIndex: 1,
          min: 0,
          max: xMax,
          axisLine: { lineStyle: { color: "#1e293b" } },
          axisLabel: { show: false },
          axisTick: { show: false },
          splitLine: { lineStyle: { color: "rgba(148, 163, 184, 0.08)" } },
        },
        {
          type: "value",
          gridIndex: 2,
          min: 0,
          max: xMax,
          axisLine: { lineStyle: { color: "#334155" } },
          axisLabel: {
            color: "#94a3b8",
            fontFamily: "'JetBrains Mono', monospace",
            fontSize: 10,
            formatter: (v: number) => `${v}m`,
          },
          splitLine: { lineStyle: { color: "rgba(148, 163, 184, 0.08)" } },
        },
      ],
      yAxis: [
        {
          type: "value",
          gridIndex: 0,
          min: 0,
          max: 360,
          interval: 90,
          name: "KM/H",
          nameLocation: "middle",
          nameGap: 38,
          nameTextStyle: { color: "#94a3b8", fontSize: 10, fontFamily: "'JetBrains Mono', monospace" },
          axisLabel: { color: "#94a3b8", fontFamily: "'JetBrains Mono', monospace", fontSize: 10 },
          splitLine: { lineStyle: { color: "rgba(148, 163, 184, 0.08)" } },
        },
        {
          type: "value",
          gridIndex: 1,
          min: 0,
          max: 100,
          interval: 50,
          name: "THR %",
          nameLocation: "middle",
          nameGap: 38,
          nameTextStyle: { color: "#00e676", fontSize: 10, fontFamily: "'JetBrains Mono', monospace" },
          axisLabel: { color: "#64748b", fontFamily: "'JetBrains Mono', monospace", fontSize: 9 },
          splitLine: { lineStyle: { color: "rgba(148, 163, 184, 0.07)" } },
        },
        {
          type: "value",
          gridIndex: 2,
          min: 0,
          max: 100,
          interval: 50,
          name: "BRK %",
          nameLocation: "middle",
          nameGap: 38,
          nameTextStyle: { color: "#ff3b5c", fontSize: 10, fontFamily: "'JetBrains Mono', monospace" },
          axisLabel: { color: "#64748b", fontFamily: "'JetBrains Mono', monospace", fontSize: 9 },
          splitLine: { lineStyle: { color: "rgba(148, 163, 184, 0.07)" } },
        },
      ],
      series: [
        // Speed — Reference Lap (ghost dashed)
        {
          name: "Ref Speed",
          type: "line",
          xAxisIndex: 0,
          yAxisIndex: 0,
          showSymbol: false,
          sampling: "lttb",
          lineStyle: { color: "rgba(192, 132, 252, 0.72)", width: 1.5, type: "dashed" },
          data: refSeries.speed,
        },
        // Speed — Current Lap (solid)
        {
          name: "Live Speed",
          type: "line",
          xAxisIndex: 0,
          yAxisIndex: 0,
          showSymbol: false,
          lineStyle: { color: carColor, width: 2.2 },
          areaStyle: {
            color: new echarts.graphic.LinearGradient(0, 0, 0, 1, [
              { offset: 0, color: `${carColor}30` },
              { offset: 1, color: `${carColor}00` },
            ]),
          },
          markLine: cursorLine,
          data: curSpeed,
        },
        // Throttle — Reference Lap
        {
          name: "Ref Throttle",
          type: "line",
          xAxisIndex: 1,
          yAxisIndex: 1,
          showSymbol: false,
          lineStyle: { color: "rgba(0, 230, 118, 0.35)", width: 1.2, type: "dashed" },
          data: refSeries.throttle,
        },
        // Throttle — Current Lap
        {
          name: "Live Throttle",
          type: "line",
          xAxisIndex: 1,
          yAxisIndex: 1,
          showSymbol: false,
          lineStyle: { color: "#00e676", width: 1.8 },
          areaStyle: { color: "rgba(0, 230, 118, 0.14)" },
          markLine: cursorLine,
          data: curThrottle,
        },
        // Brake — Reference Lap
        {
          name: "Ref Brake",
          type: "line",
          xAxisIndex: 2,
          yAxisIndex: 2,
          showSymbol: false,
          lineStyle: { color: "rgba(255, 59, 92, 0.38)", width: 1.2, type: "dashed" },
          data: refSeries.brake,
        },
        // Brake — Current Lap
        {
          name: "Live Brake",
          type: "line",
          xAxisIndex: 2,
          yAxisIndex: 2,
          showSymbol: false,
          lineStyle: { color: "#ff3b5c", width: 1.8 },
          areaStyle: { color: "rgba(255, 59, 92, 0.18)" },
          markLine: cursorLine,
          data: curBrake,
        },
      ],
    };

    chart.setOption(option, { notMerge: false, lazyUpdate: true });
  }, [currentTrace, refSeries, referenceLap, trackLengthM, driver, selectedCar?.lap_distance_meters]);

  return (
    <div className="pw-panel pw-charts-panel">
      <div className="pw-panel-header">
        <div>
          <span className="pw-panel-title">DISTANCE-INDEXED TELEMETRY (SPEED • THROTTLE • BRAKE)</span>
          <span className="pw-panel-sub">X-Axis: Lap Distance (meters, 5m buckets)</span>
        </div>
        <div className="pw-chart-legend">
          {driver && (
            <span>
              <i className="solid" style={{ background: driver.color }} />
              CURRENT: {driver.code} #{selectedCar?.car_id} (L{selectedCar?.lap_number})
            </span>
          )}
          {referenceLap && refDriver && (
            <span>
              <i className="dashed" />
              REF: {refDriver.code} #{referenceLap.car_id} ({formatLapTime(referenceLap.lap_time_ms)})
            </span>
          )}
        </div>
      </div>
      <div className="pw-echarts-host" ref={containerRef} />
    </div>
  );
};
