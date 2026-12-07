import messages from "./messages.json" with { type: "json" };

const texts: Record<string, string> = {};
function collect(value: unknown, prefix = "") {
  if (!value || typeof value !== "object") return;
  for (const [key, text] of Object.entries(value)) {
    const path = prefix ? `${prefix}.${key}` : key;
    if (typeof text === "string") texts[path] = text;
    else collect(text, path);
  }
}
// 作者：long。固定中文后只展开一次文案索引，保留历史含点键和动态枚举键，无需语言库和渲染订阅。
collect(messages);

export function t(key: string, values: Record<string, string | number> = {}): string {
  const text = texts[key] ?? key;
  return text.replace(/{{\s*([^{}]+?)\s*}}/g, (placeholder, name: string) =>
    Object.hasOwn(values, name) ? String(values[name]) : placeholder,
  );
}
