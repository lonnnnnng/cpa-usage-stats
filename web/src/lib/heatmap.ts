import type { TrendPoint } from "../types/index.ts";
import { formatDisplayDateKey, parseBackendTimestamp } from "./utils.ts";

export type HeatmapMetric = "tokens" | "requests" | "cost";
export const HEATMAP_WEEKS = 26;
const DAYS = 7;
const DAY_MS = 86_400_000;

function startOfDay(date: Date): Date {
  // 作者：long。使用北京时间的日期并锚定在 UTC 中午，避免 UTC+8 的午夜落在前一天/后一天。
  const [year, month, day] = formatDisplayDateKey(date).split("-").map(Number);
  return new Date(Date.UTC(year, month - 1, day, 12));
}

/** 热力图按周列排布，这里取包含该日的周一作为列起点。 */
function startOfWeek(date: Date): Date {
  const next = startOfDay(date);
  next.setUTCDate(next.getUTCDate() - ((next.getUTCDay() + 6) % 7));
  return next;
}

type Cell = { key: string; date: Date; value: number; level: number };

// 作者：long。共享纯计算入口，确保今日累计、北京时间跨日与按天桶使用同一套展示口径。
export function buildActivityHeatmap(
  trend: TrendPoint[],
  hourly: boolean,
  metric: HeatmapMetric,
  costRate: number | null,
  now = new Date(),
) {
  const valueByDay = new Map<string, number>();
  for (const point of trend) {
    const date = parseBackendTimestamp(point.bucket, hourly ? "hour" : "day");
    if (!date) continue;
    const key = formatDisplayDateKey(date);
    const value =
      metric === "tokens"
        ? point.tokens
        : metric === "requests"
          ? point.requests
          : costRate === null
            ? 0
            : point.tokens * costRate;
    valueByDay.set(key, (valueByDay.get(key) ?? 0) + value);
  }
  const today = startOfDay(now);
  const firstWeek = startOfWeek(new Date(today.getTime() - (HEATMAP_WEEKS - 1) * 7 * DAY_MS));
  const values: number[] = [];
  const matrix: Cell[][] = [];
  const labels: { index: number; text: string }[] = [];

  for (let week = 0; week < HEATMAP_WEEKS; week++) {
    const column: Cell[] = [];
    for (let day = 0; day < DAYS; day++) {
      const date = new Date(firstWeek.getTime() + (week * DAYS + day) * DAY_MS);
      const key = formatDisplayDateKey(date);
      const future = date.getTime() > today.getTime();
      // 作者：long。当天尚未结束也必须展示已产生的用量；只排除未来日期，不能把今日小时桶清零。
      const value = future ? 0 : (valueByDay.get(key) ?? 0);
      if (!future) values.push(value);
      column.push({ key, date, value, level: 0 });
    }
    const first = column[0].date;
    if (first.getUTCDate() <= DAYS) {
      labels.push({ index: week, text: `${first.getUTCMonth() + 1}/${first.getUTCDate()}` });
    }
    matrix.push(column);
  }

  const peak = Math.max(1, ...values);
  for (const column of matrix) {
    for (const cell of column) {
      cell.level = cell.value <= 0 ? 0 : Math.min(4, Math.ceil((cell.value / peak) * 4));
    }
  }

  return {
    weeks: matrix,
    monthLabels: labels,
    max: peak,
    total: values.reduce((sum, value) => sum + value, 0),
  };
}
