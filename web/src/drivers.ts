export interface DriverInfo {
  code: string;
  name: string;
  team: string;
  color: string;
}

const F1_2023_DRIVERS: Record<number, DriverInfo> = {
  1: { code: "VER", name: "Max Verstappen", team: "Red Bull Racing", color: "#3671C6" },
  11: { code: "PER", name: "Sergio Pérez", team: "Red Bull Racing", color: "#3671C6" },
  44: { code: "HAM", name: "Lewis Hamilton", team: "Mercedes", color: "#27F4D2" },
  63: { code: "RUS", name: "George Russell", team: "Mercedes", color: "#27F4D2" },
  16: { code: "LEC", name: "Charles Leclerc", team: "Ferrari", color: "#E8002D" },
  55: { code: "SAI", name: "Carlos Sainz", team: "Ferrari", color: "#E8002D" },
  4: { code: "NOR", name: "Lando Norris", team: "McLaren", color: "#FF8000" },
  81: { code: "PIA", name: "Oscar Piastri", team: "McLaren", color: "#FF8000" },
  14: { code: "ALO", name: "Fernando Alonso", team: "Aston Martin", color: "#229971" },
  18: { code: "STR", name: "Lance Stroll", team: "Aston Martin", color: "#229971" },
  10: { code: "GAS", name: "Pierre Gasly", team: "Alpine", color: "#0093CC" },
  31: { code: "OCO", name: "Esteban Ocon", team: "Alpine", color: "#0093CC" },
  23: { code: "ALB", name: "Alexander Albon", team: "Williams", color: "#64C4FF" },
  2: { code: "SAR", name: "Logan Sargeant", team: "Williams", color: "#64C4FF" },
  22: { code: "TSU", name: "Yuki Tsunoda", team: "AlphaTauri", color: "#5E8FAA" },
  3: { code: "RIC", name: "Daniel Ricciardo", team: "AlphaTauri", color: "#5E8FAA" },
  77: { code: "BOT", name: "Valtteri Bottas", team: "Alfa Romeo", color: "#C92D4B" },
  24: { code: "ZHO", name: "Guanyu Zhou", team: "Alfa Romeo", color: "#C92D4B" },
  27: { code: "HUL", name: "Nico Hülkenberg", team: "Haas", color: "#B6BABD" },
  20: { code: "MAG", name: "Kevin Magnussen", team: "Haas", color: "#B6BABD" },
};

const FALLBACK_PALETTE = [
  "#38bdf8",
  "#34d399",
  "#f472b6",
  "#fbbf24",
  "#a78bfa",
  "#fb7185",
  "#2dd4bf",
  "#f97316",
];

export function getDriverInfo(carId: number): DriverInfo {
  const known = F1_2023_DRIVERS[carId];
  if (known) return known;
  return {
    code: `C${carId}`,
    name: `Car #${carId}`,
    team: "Telemetry Grid",
    color: FALLBACK_PALETTE[carId % FALLBACK_PALETTE.length],
  };
}

export function formatLapTime(ms: number | undefined | null): string {
  if (!ms || ms <= 0 || !Number.isFinite(ms)) return "—:—.———";
  const totalSec = ms / 1000;
  const mins = Math.floor(totalSec / 60);
  const secs = totalSec - mins * 60;
  const whole = Math.floor(secs);
  const millis = Math.round((secs - whole) * 1000);
  const adjWhole = millis === 1000 ? whole + 1 : whole;
  const adjMillis = millis === 1000 ? 0 : millis;
  return `${mins}:${String(adjWhole).padStart(2, "0")}.${String(adjMillis).padStart(3, "0")}`;
}

export function formatDeltaSeconds(ms: number | undefined | null, hasDelta: boolean): string {
  if (!hasDelta || ms === undefined || ms === null || !Number.isFinite(ms)) return "—.———";
  const sign = ms > 0.5 ? "+" : ms < -0.5 ? "-" : "±";
  return `${sign}${(Math.abs(ms) / 1000).toFixed(3)}`;
}

export function formatGear(gear: number): string {
  if (gear < 0) return "R";
  if (gear === 0) return "N";
  return String(gear);
}
