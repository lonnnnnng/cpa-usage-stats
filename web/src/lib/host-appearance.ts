/** 作者：long。同源 CPA 没有主题消息协议，只观察父页公开主题属性；不读取或传递鉴权数据。 */
export function initializeAppearance(win: Window = window): () => void {
  const root = win.document.documentElement;
  const system = win.matchMedia("(prefers-color-scheme: dark)");
  let host: HTMLElement | null = null;
  try {
    if (
      win.parent !== win &&
      win.parent.location.origin === win.location.origin &&
      /^#\/plugin-pages\/cpa-usage-stats(?:\/|$)/.test(win.parent.location.hash)
    ) {
      host = win.parent.document.documentElement;
    }
  } catch {
    // 作者：long。跨源或沙箱宿主不允许读 DOM 时保持独立页面行为，不尝试绕过同源限制。
  }
  const apply = () => {
    const theme = host?.getAttribute("data-theme");
    const applied = host
      ? theme === "dark" || theme === "white"
        ? theme
        : "light"
      : system.matches
        ? "dark"
        : "white";
    root.setAttribute("data-theme", applied);
    root.toggleAttribute("data-cpa-embedded", host !== null);
  };
  apply();
  const observer = new MutationObserver(apply);
  if (host) observer.observe(host, { attributes: true, attributeFilter: ["data-theme"] });
  else system.addEventListener("change", apply);
  return () => {
    observer.disconnect();
    system.removeEventListener("change", apply);
  };
}
