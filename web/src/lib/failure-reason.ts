import type { StoredRecord } from "@/types";

type FailureContent = Pick<StoredRecord, "error_type" | "failure_body">;

/** 作者：long。上游错误正文结构不统一，优先显示可读消息并保留原始正文供诊断弹框查看。 */
export function failureDetails(record: FailureContent): string[] {
  const message = extractFailureMessage(record.failure_body);
  return [record.error_type?.trim(), message].filter(
    (part, index, values): part is string => Boolean(part) && values.indexOf(part) === index,
  );
}

function extractFailureMessage(body?: string): string {
  const text = body?.replace(/\s+/g, " ").trim();
  if (!text) return "";
  try {
    const parsed: unknown = JSON.parse(text);
    if (!parsed || typeof parsed !== "object") return text;
    const root = parsed as Record<string, unknown>;
    const nested = root.error && typeof root.error === "object" ? (root.error as Record<string, unknown>) : null;
    const message = [
      nested?.message,
      typeof root.error === "string" ? root.error : undefined,
      root.message,
      root.error_description,
      root.detail,
      root.reason,
    ].find((value): value is string => typeof value === "string" && Boolean(value.trim()));
    return message?.trim() || text;
  } catch {
    return text;
  }
}
