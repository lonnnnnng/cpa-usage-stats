import assert from "node:assert/strict";
import { test } from "node:test";
import { dragClocks, rangeDraft, recentRange, resolveRange } from "../src/lib/time-range.ts";

const today = rangeDraft({ startTime: "", endTime: "" }, new Date("2026-12-31T15:59:01Z"));
test("北京当天覆盖到跨年零点，整天回显为 24:00", () => {
  const full = { startTime: "2026-12-31T00:00", endTime: "2027-01-01T00:00" };
  assert.deepEqual(resolveRange(today), full);
  assert.equal(rangeDraft(full).to, "24:00");
  assert.deepEqual(resolveRange(rangeDraft(full)), full);
});
test("快捷区间包含当前分钟，按北京时间跨日", () => {
  assert.deepEqual(recentRange(1, new Date("2026-12-31T16:10:33Z")), {
    startTime: "2026-12-31T23:11",
    endTime: "2027-01-01T00:11",
  });
});
test("同日双向拖动得到同一时段，最右端覆盖全天最后一刻", () => {
  assert.deepEqual(dragClocks(180, 420, false), { from: "03:00", to: "07:00" });
  assert.deepEqual(dragClocks(420, 180, false), dragClocks(180, 420, false));
  assert.deepEqual(dragClocks(1440, 1440, false), { from: "23:45", to: "24:00" });
});
test("跨天拖选可从晚间到次日凌晨，区间重新打开不改变边界", () => {
  const range = { startTime: "2026-12-31T22:00", endTime: "2027-01-01T02:00" };
  assert.deepEqual(resolveRange({ ...rangeDraft(range), ...dragClocks(1320, 120, true) }), range);
  assert.deepEqual(resolveRange(rangeDraft(range)), range);
});
test("分钟微调允许单边查询，拒绝相等、反向和非法时分", () => {
  assert.deepEqual(resolveRange({ ...today, from: "", to: "08:09" }), { startTime: "", endTime: "2026-12-31T08:09" });
  for (const to of ["12:34", "12:00", "24:01", "22:60", "22:"]) {
    assert.equal(resolveRange({ ...today, from: "12:34", to }), null);
  }
});
