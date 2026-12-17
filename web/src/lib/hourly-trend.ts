import type { TimeRange, TrendPoint } from "@/types";
import { formatDateTimeFull } from "./utils.ts";

/** 作者：long。今日和昨日都固定补齐24个北京时间小时，让坐标轴不随有数据的小时变化。 */
export function completeHourlyTrend(data: TrendPoint[], range: TimeRange, now = new Date()): TrendPoint[] {
  if (range !== "today" && range !== "yesterday") return data;

  const hourMs = 3_600_000;
  // 作者：long。北京时间没有夏令时，先取选中日期的零点，再按 SQLite 的 UTC 小时桶匹配数据。
  const selectedDay = range === "today" ? now : new Date(now.getTime() - 24 * hourMs);
  const date = formatDateTimeFull(selectedDay.toISOString()).slice(0, 10);
  const start = Date.parse(`${date}T00:00:00+08:00`);
  const byBucket = new Map(data.map((point) => [point.bucket, point]));
  return Array.from({ length: 24 }, (_, hour) => {
    const bucket = new Date(start + hour * hourMs).toISOString().slice(0, 13).replace("T", " ");
    return (
      byBucket.get(bucket) ?? {
        bucket,
        requests: 0,
        failed: 0,
        tokens: 0,
        input_tokens: 0,
        output_tokens: 0,
        avg_latency_ms: 0,
        p95_latency_ms: 0,
      }
    );
  });
}
