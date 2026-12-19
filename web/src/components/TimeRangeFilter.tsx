import { Popover } from "@base-ui/react/popover";
import { format, isSameDay } from "date-fns";
import { zhCN } from "date-fns/locale/zh-CN";
import { CalendarClock, ChevronLeft, ChevronRight } from "lucide-react";
import { type PointerEvent, useRef, useState } from "react";
import DatePicker from "react-datepicker";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { t } from "@/lib/messages";
import { clockMinutes, dragClocks, rangeDraft, recentRange, resolveRange, type TimeBounds } from "@/lib/time-range";

type Props = TimeBounds & { onChange: (bounds: TimeBounds) => void };

function pointerMinute(event: PointerEvent<HTMLFieldSetElement>) {
  const { left, width } = event.currentTarget.getBoundingClientRect();
  const ratio = Math.max(0, Math.min(1, (event.clientX - left) / width));
  return Math.round(ratio * 96) * 15;
}

function display(value: string) {
  return value ? value.replace("T", " ") : "不限";
}

export function TimeRangeFilter({ startTime, endTime, onChange }: Props) {
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState(() => rangeDraft({ startTime, endTime }));
  const anchor = useRef<number | null>(null);
  const { first, last, from, to } = draft;
  const multipleDays = Boolean(last && !isSameDay(first, last));
  const bounds = resolveRange(draft);
  const title = t("records.filter.time_range");
  const selected = startTime || endTime;
  const label = selected ? `${title}：${display(startTime)} 至 ${display(endTime)}` : title;

  // 作者：long。日历、拖动和微调仅修改草稿，确认时明细和汇总共用同一对边界。
  function apply(next: TimeBounds) {
    onChange(next);
    setOpen(false);
  }
  function drag(event: PointerEvent<HTMLFieldSetElement>) {
    if (anchor.current === null || !event.currentTarget.hasPointerCapture(event.pointerId)) return;
    const clocks = dragClocks(anchor.current, pointerMinute(event), multipleDays);
    setDraft((current) => ({ ...current, ...clocks, last: current.last ?? current.first }));
  }

  const start = clockMinutes(from) ?? 0;
  const end = clockMinutes(to) ?? 1440;
  const segments = !bounds
    ? []
    : end < start
      ? [
          [start, 1440],
          [0, end],
        ]
      : [[start, end]];

  return (
    <Popover.Root
      open={open}
      onOpenChange={(next) => {
        anchor.current = null;
        if (next) setDraft(rangeDraft({ startTime, endTime }));
        setOpen(next);
      }}
    >
      <Popover.Trigger
        aria-label={label}
        title={label}
        className="flex h-10 w-full min-w-0 items-center gap-1.5 rounded-lg border border-input bg-card px-2 text-left text-xs outline-none hover:bg-muted focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/20"
      >
        <CalendarClock className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        {selected ? (
          <span className="grid text-[11px] leading-4 whitespace-nowrap tabular-nums">
            <span>{display(startTime)}</span>
            <span>{display(endTime)}</span>
          </span>
        ) : (
          title
        )}
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Positioner
          side="bottom"
          align="start"
          sideOffset={6}
          collisionPadding={8}
          collisionAvoidance={{ side: "shift", align: "shift" }}
          className="z-50"
        >
          <Popover.Popup className="grid max-h-[calc(100dvh-16px)] w-[min(22rem,calc(100vw-20px))] gap-2.5 overflow-y-auto rounded-xl border bg-popover p-3 text-sm text-popover-foreground shadow-[var(--floating-shadow)] outline-none">
            <div className="flex items-center justify-between">
              <Popover.Title className="font-semibold">{title}</Popover.Title>
              <span className="text-xs text-muted-foreground">北京时间</span>
            </div>
            <div className="grid grid-cols-3 gap-2">
              {[1, 6, 24].map((hours) => (
                <Button key={hours} variant="outline" size="xs" onClick={() => apply(recentRange(hours))}>
                  近 {hours} 小时
                </Button>
              ))}
            </div>
            <DatePicker
              inline
              locale={zhCN}
              selectsRange
              swapRange
              shouldCloseOnSelect={false}
              startDate={first}
              endDate={last}
              selected={first}
              calendarClassName="cpa-range-calendar"
              renderCustomHeader={({ date, decreaseMonth, increaseMonth }) => (
                <div className="flex items-center justify-between border-t pt-1 text-[13px] font-semibold">
                  <Button variant="ghost" size="icon-xs" aria-label="上个月" onClick={decreaseMonth}>
                    <ChevronLeft />
                  </Button>
                  {format(date, "yyyy年M月")}
                  <Button variant="ghost" size="icon-xs" aria-label="下个月" onClick={increaseMonth}>
                    <ChevronRight />
                  </Button>
                </div>
              )}
              onChange={([first, last]) => {
                // 作者：long。点一天就能直接拖选时段，第二个日期仅在需要跨天时选择。
                if (first) setDraft((current) => ({ ...current, first, last }));
              }}
            />
            <fieldset
              id="records-time-range-track"
              className="touch-none cursor-crosshair select-none"
              onPointerDown={(event) => {
                if (!event.isPrimary || event.button !== 0) return;
                event.currentTarget.setPointerCapture(event.pointerId);
                anchor.current = pointerMinute(event);
                drag(event);
              }}
              onPointerMove={drag}
              onPointerUp={(event) => {
                drag(event);
                anchor.current = null;
              }}
              onLostPointerCapture={() => {
                anchor.current = null;
              }}
            >
              <legend className="text-xs text-muted-foreground">拖动选择起止时间，可在下方微调至分钟</legend>
              <div className="relative my-2.5 h-2 rounded-full bg-muted" aria-hidden="true">
                {segments.map(([a, b]) => (
                  <span
                    key={a}
                    className="cpa-time-range-selected"
                    style={{ left: `${a / 14.4}%`, width: `${(b - a) / 14.4}%` }}
                  />
                ))}
              </div>
              <div className="flex justify-between text-[11px] text-muted-foreground tabular-nums" aria-hidden="true">
                {["00", "06", "12", "18", "24"].map((hour) => (
                  <span key={hour}>{hour}</span>
                ))}
              </div>
            </fieldset>
            <div className="grid grid-cols-2 gap-3">
              {(["from", "to"] as const).map((bound) => {
                const isStart = bound === "from";
                const name = t(isStart ? "records.filter.start_time" : "records.filter.end_time");
                return (
                  <label key={bound} htmlFor={`records-range-${bound}`} className="grid gap-1 text-xs">
                    <span className="flex justify-between text-muted-foreground">
                      {name}
                      <span>{format(isStart ? first : (last ?? first), "yyyy-MM-dd")}</span>
                    </span>
                    <Input
                      id={`records-range-${bound}`}
                      aria-label={name}
                      maxLength={5}
                      placeholder="不限"
                      inputMode="numeric"
                      className="h-8 text-center font-mono tabular-nums"
                      value={draft[bound]}
                      onChange={(event) => {
                        const value = event.target.value.replace("：", ":").replace(/^(\d{2})(\d{1,2})$/, "$1:$2");
                        setDraft((current) => ({ ...current, [bound]: value }));
                      }}
                    />
                  </label>
                );
              })}
            </div>
            {!bounds && (
              <p role="alert" className="text-xs text-destructive">
                请使用 HH:mm 格式，结束时间须晚于开始时间
              </p>
            )}
            <div className="flex items-center gap-2 border-t pt-2">
              <Button
                size="xs"
                variant="ghost"
                className="mr-auto"
                onClick={() => apply({ startTime: "", endTime: "" })}
              >
                清除区间
              </Button>
              <Button size="xs" variant="ghost" onClick={() => setOpen(false)}>
                {t("common.cancel")}
              </Button>
              <Button size="xs" disabled={!bounds} onClick={() => bounds && apply(bounds)}>
                应用
              </Button>
            </div>
          </Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
  );
}
