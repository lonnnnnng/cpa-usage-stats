import { addDays, format } from "date-fns";
import { formatDateTimeFull } from "./utils.ts";

export type TimeBounds = { startTime: string; endTime: string };
export type RangeDraft = {
  first: Date;
  last: Date | null;
  from: string;
  to: string;
};

function beijingMinute(now: Date) {
  return formatDateTimeFull(now.toISOString()).slice(0, 16).replace(" ", "T");
}

// 作者：long。结束边界不包含在查询里，按分钟向上取整才能包含刚发生的请求。
export function recentRange(hours: number, now = new Date()): TimeBounds {
  const end = Math.ceil(now.getTime() / 60000) * 60000;
  return { startTime: beijingMinute(new Date(end - hours * 3600000)), endTime: beijingMinute(new Date(end)) };
}

export function rangeDraft({ startTime, endTime }: TimeBounds, now = new Date()): RangeDraft {
  // 作者：long。日历只接收本地日期，时分独立保存，防止浏览器时区或夏令时改写北京时间。
  const day = (value: string) => new Date(`${value.slice(0, 10)}T12:00`);
  const empty = !startTime && !endTime;
  const first = day(startTime || endTime || beijingMinute(now));
  const midnight = endTime.endsWith("T00:00") && startTime && startTime.slice(0, 10) < endTime.slice(0, 10);
  return {
    first,
    last: endTime ? addDays(day(endTime), midnight ? -1 : 0) : first,
    from: empty ? "00:00" : startTime.slice(11),
    to: empty || midnight ? "24:00" : endTime.slice(11),
  };
}

export function clockMinutes(clock: string) {
  if (clock === "24:00") return 1440;
  if (!/^([01]\d|2[0-3]):[0-5]\d$/.test(clock)) return null;
  return Number(clock.slice(0, 2)) * 60 + Number(clock.slice(3));
}

export function resolveRange({ first, last, from, to }: RangeDraft): TimeBounds | null {
  if ((from && clockMinutes(from) === null) || from === "24:00" || (to && clockMinutes(to) === null)) return null;
  // 作者：long。整天按次日零点截断，保留最后一分钟内含秒和毫秒的记录。
  const endDay = to === "24:00" ? addDays(last ?? first, 1) : (last ?? first);
  const startTime = from ? `${format(first, "yyyy-MM-dd")}T${from}` : "";
  const endTime = to ? `${format(endDay, "yyyy-MM-dd")}T${to === "24:00" ? "00:00" : to}` : "";
  return startTime && endTime && startTime >= endTime ? null : { startTime, endTime };
}

export function dragClocks(anchor: number, cursor: number, multipleDays: boolean) {
  const clock = (minute: number) =>
    `${String(Math.floor(minute / 60)).padStart(2, "0")}:${String(minute % 60).padStart(2, "0")}`;
  // 作者：long。同一天反向拖选也取早到晚，跨天则允许从前一天晚上拖到后一天早上。
  const start = Math.min(1425, multipleDays ? anchor : Math.min(anchor, cursor));
  const end = multipleDays ? cursor : Math.max(anchor, cursor, start + 15);
  return { from: clock(start), to: clock(end) };
}
