# CPA 管理中心样式对齐

参考 [Cli-Proxy-API-Management-Center](https://github.com/router-for-me/Cli-Proxy-API-Management-Center/tree/d4c948e95278cd73f8b9f9a1d949bb43f90cdd3d)，2026-12-08 固定提交 `d4c948e95278cd73f8b9f9a1d949bb43f90cdd3d`。

## 外观与布局

以宿主普通工作台页面为准：页面填满宿主工作区，不另设窄版最大宽度；CPA 插件资源容器不带内边距，因此插件在嵌入时自行保留与普通页面一致的横向留白及 70px/移动端 90px 顶部避让。系统无衬线字体，数字等宽。主色浅色 `#0e3f66`，深色文字强调 `#5fa8de` / 按钮填充 `#1d5f8f`。纯白底 `#ffffff`；暖浅色页面 `#efece5` / 卡片 `#fbfaf6`；深色页面 `#151412` / 卡片 `#16171b`。边框使用主题灰阶，状态保持红/绿/琥珀语义。

页面以主导航开头，时间范围使用小型分段控件。刷新和管理密钥按钮放在价格数据源左侧，同处导航下方工具栏。14 个指标卡使用 14px 圆角，桌面 7 列 × 2 行、卡片内边距 14px、卡片间距 8px，窄屏使用 3/2/1 列。走势与维度排列为 2:1。调用明细的“数据传输”列分行显示请求与响应，按 1024 进位显示 B、KB、MB、GB，未采集显示 —。记录页保留局部横向滚动。控件 36–40px，菜单 12px 圆角，弹窗保持清晰的标题、正文与操作边界。

不复制CPA首页的超大状态标题和装饰动态曲线：统计插件的主要任务是读取指标与检索调用明细，保持数据密度和快速加载。保留固定中文、K/M、USD，不恢复主题/语言/显示设置、热力图或终态功能。

## 嵌入契约

CPA资源页使用同源iframe，没有主题postMessage协议。仅当同源父页面处于 `#/plugin-pages/cpa-usage-stats/...` 时，读取父HTML的 `data-theme`，通过MutationObserver跟随变化；不读取主题存储、不交换密钥。父级无属性对应CPA暖浅色，white/dark对应其显式主题。跨源/独立打开使用系统主题。首次React渲染前应用，避免主题闪烁。

识别到宿主时为其浮动顶栏留出70px（移动端90px）。不添加侧栏或复制宿主全局导航。接口、认证、分页、统计、按需查询及缓存契约保持原样。

## 参考位置

- `src/styles/themes.scss`、`variables.scss`：颜色、间距、字体和动效。
- `features/providers/components/ProvidersHeader.module.scss`：普通页头。
- `features/authFiles/components/ProviderTabs.module.scss`：下划线导航。
- `features/dashboard/dashboard.module.scss`：统计卡与图表容器。
- `components/ui/Select.module.scss`、`styles/components.scss`：控件、表格、弹框。
- `features/plugins/PluginResourcePage.tsx`、`stores/useThemeStore.ts`：嵌入与主题约定。

样式适配使用上游MIT许可，见 THIRD_PARTY_NOTICES.md。

## 指标高亮（2026-12-08 用户补充）

总览和明细共享指标色：请求普鲁士蓝、总Token蓝、输入青蓝、输出紫、推理/成本琥珀、缓存读取青绿、写入橙色。总览用细色标、图标和主值形成层级；明细的Token、缓存率、费用及TPS使用相同语义。耗时/TPS继续保留快慢分档，不把所有状态强制染成同一颜色。深色使用提亮色阶，保留文字、单位与图标识别，不能只用颜色表达含义。
