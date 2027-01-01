# cpa-usage-stats

[English](README.en.md)

CLIProxyAPI（CPA 8.2.0+）用量统计插件：通过 ABI v2 usage 接口采集请求与 Token 用量，异步写入 SQLite，并提供内嵌看板。插件仅导出 CPA ABI v2 初始化入口，不兼容 ABI v1 宿主。

## Fork 修复说明

本仓库 fork 自 [tom2almighty/cpa-usage-stats](https://github.com/tom2almighty/cpa-usage-stats)，保留上游作者与 AGPL-3.0 许可证。

- 管理请求固定同源，并拒绝重定向，移除可能将管理密钥发送至外站的 `api_base` 页面参数。
- 运行时统计通过实例快照传递，修复统计查询与重配置/暂停并发时递归读锁可能造成的死锁。
- 汇总改为一次窄列扫描，保留原分组、缓存计费和百分位口径；空间统计分别走计数与时间端点查询。
- 首页、明细、筛选选项独立加载，翻页不重新计算汇总；定时刷新复用在途请求，避免慢请求叠加。
- 增加前端安全与后端并发回归测试。本仓库的插件源与 Releases 指向 fork 修复版；原作者的上游源不包含本 fork 的独立修复。

### 已同步的上游改进

- 管理中心 v2 保存凭据兼容（`a8ee040`）：只读取同主机、明确选择记住密码的 v2 状态，保留本插件和面板密钥优先级。
- Kimi/Moonshot 定价映射（`ca686b3`）与 Google RPC 错误原因分类（`136d895`）。错误分类用于新写入记录，历史记录不回填。
- 多模态 Token（`a1a1c70`）与缓存写入 5 分钟/1 小时 TTL 明细（`ace0ed1`）：在调用明细中记录并展示可选细分；未报告的字段省略，明确的零值显示为 0。

这些改进来自 [tom2almighty/cpa-usage-stats](https://github.com/tom2almighty/cpa-usage-stats)，已适配本 fork 的汇总优化、时间处理和安全测试。数据库仅追加 13 个可空列，旧记录保留；细分是否存在取决于宿主和模型上游是否报告，不能从历史总量恢复。细分用于查看原始用量，费用仍沿用现有总量计价。

## 项目简介

- 采集请求、Token、延迟、失败等用量数据，按批异步写入 SQLite。
- 内置看板：用量总览（指标卡、走势、维度分布）、调用明细和空间占用。
- 支持数据保留天数、模型排除、批量写入参数等配置。

## 增强能力

### 请求与响应大小

调用明细增加“数据传输”列，用量总览显示请求体总量、响应体总量及各自已采集条数，桌面采用 7 列 × 2 行的紧凑指标卡。字节数按 1024 进位显示 B、KB、MB、GB。

请求体取 CPA 认证后请求拦截钩子的 payload 长度，成功非流式响应取响应钩子的正文长度，流式响应按 RequestID 累加数据块并跳过 header-init。CPA 为 usage 与拦截钩子分别生成 RequestID，插件使用共同的 TraceID 和模型关联它们；同一关联对应多条 usage 时只写入首条，钩子匹配本身有歧义时留空，避免总量重复。失败响应依钩子覆盖情况显示缺失或已观察到的部分。统计值对应插件钩子的 payload 字节。

usage 异步事件与响应钩子可交错到达，后台批量补齐已入库记录并刷新概览缓存。临时关联仅保留计数，最多 8192 项，空闲 30 分钟后过期。新列为可空整数，历史记录显示 —，采集到空正文显示 0 B。总览按当前时间范围累加已采集的值。

插件最高协商 RPC schema 16。CPA 8.2.0 以 ABI v2 提供类型化帧和二进制正文 segment，插件用量和管理请求直接按结构解码；请求/响应正文统计只借用 segment 并读取长度，避免 JSON/Base64 编码和整段复制。schema 13 的请求体省略能力继续生效，schema 14–16 的会话绑定能力需要显式声明，当前插件没有声明这些能力。

当前实现兼容 CPA v8 的 `UsageRecord.SelectionID`：

- 调用明细保存调度选择 ID，并支持 Trace/Selection/Session 筛选与聚合；
- 旧 SQLite 数据库采用追加式迁移；Worker 停止幂等，批量写入失败会有限重试并报告 `write_errors`。

### 用量可靠性与升级

请求终态功能已移除，不再注册 `request.complete` 能力、提供终态接口或返回相关统计字段。升级到数据库 schema v2 时，会永久删除旧 `request_lifecycle` 表及从属索引，并执行 VACUUM 与 WAL 截断回收磁盘空间；用量记录保留。迁移只在旧版库首次打开时执行，回收失败不会推进版本，下次启动可重试。旧插件不支持 schema v2，不能直接加载升级后的库。

CPA 的非空 Request ID 表示唯一执行实例。插件在保留窗口内忽略重复 ID 的后续用量投递，采用首次写入值；保留历史重复数据，也兼容没有 ID 的旧记录。队列满或插件暂停时返回明确拒收错误，支持重试的宿主路径可据此重投；普通本地宿主不保证重试，成功回执只表示接受异步队列，不代表已经持久化。

### 调用明细筛选

提供商和出站 Base URL 按忽略大小写的字面子串筛选；来源和客户端 Key 精确匹配。模型、凭据与执行结果仍按各自存储值精确匹配。Trace、会话、Selection ID 精确条件收纳到“高级筛选”；Selection ID 只在调度器提供时存在。关键字按原文子串匹配请求/追踪/调度/会话 ID、模型、别名、客户端 Key 和失败正文，`%`、`_` 不作为通配符。站源三项文本条件分别防抖 300 毫秒，关键字也独立防抖；筛选影响明细、同条件汇总和按筛选清理。停留明细页时下拉选项每60秒更新，认证失败后停止自动探测。

调用明细弹框可独立查看请求模型、供应商、时间、失败状态、延迟/TPS、body 大小、Token 和计费拆分。响应模型与路由别名在与请求模型不同时展示。缓存读取兼容旧字段时明确标注；基础 Token 字段的 0 值无法区分明确零值和未上报。成本按当前价格目录及倍率估算，不代表上游账单。入站路径和成功 HTTP 状态码没有 CPA usage 数据来源，不予补造。失败响应头只保存诊断白名单字段。

### 汇总接口

`GET /v0/management/plugins/cpa-usage-stats/summary` 保持完整响应，原有 `range` 和筛选参数继续生效。

首页改用 `summary?range=all&view=dashboard`（其他范围同样支持），仅返回 KPI、完整模型分组、趋势和快照生成时间 `updated_at`。打开供应商、客户端 Key、凭据或会话维度时，再请求 `summary?range=all&view=dimension&dimension=provider|key|auth|session`；维度响应为 `dimension`、`groups` 和 `updated_at`，也支持 `dimension=model`。分组不截断，原来的各指标排行与计价功能继续保留。

新视图按数据库实例、规范化时间范围和所有实际生效的筛选条件共享聚合快照，相同条件的并发请求合并计算。没有新数据时直接复用；实际写入提交后约 5 秒触发后台刷新，旧快照遗漏的数据达到 10 秒时，新的读取会等待刷新完成。手动刷新使用 `refresh=true`，等待覆盖刷新开始前已提交用量的快照；仍在异步队列中的数据需先写入 SQLite。删除/保留清理和重配置立即失效，旧的在途结果不能重新覆盖新状态。缓存最多 8 组、约 16 MiB 估算结果内存，闲置 1 分钟后回收；过大结果完整返回但不常驻缓存。首次、失效或淘汰后的查询仍需扫描聚合，5～10 秒是数据合并窗口，不是冷查询耗时上限。

首页先用轻量 `/stats` 验证管理密钥；筛选 `/options` 进入调用明细后再加载。`updated_at` 表示聚合快照生成时间，不是最近一次请求时间。数据库读取完成后提前释放存储读锁，再进行精确百分位和分组排序；前端复用模型计价结果，自定义价格和其他标签页改价会使费用缓存失效。

旧 `view=overview` 继续即时返回五个完整维度、KPI 和趋势，省略 `view` 继续返回完整兼容响应；这两个旧接口不使用新缓存。所有接口仍需原管理密钥。

### 页面与图表

页面固定简体中文、K/M 数字单位和美元，同源嵌入 CPA 管理中心时自动跟随宿主主题，独立打开时跟随系统；已移除显示设置、语言与主题切换及其持久化偏好。使用系统字体，无外部字体下载和内嵌字体负担；中文文案采用静态插值，移除语言运行库、检测器、英文资源和未使用的 UI 组件。

- 按小时/天走势同时展示 Token 总用量柱状图（左轴）与请求次数折线图（右轴），悬停提示同时显示两个值，不再切换走势指标。
- 维度分布保留自己的指标选择，可继续查看Token、费用、请求、速度和耗时排行。

页面视觉对齐 CPA 管理中心：普鲁士蓝、同源主题同步、工作台页头、下划线导航、独立指标卡与统一表单/弹窗。嵌入时为宿主浮动顶栏留白。设计依据和边界见 [DESIGN.md](DESIGN.md)，上游许可见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。

### 指标口径

- Token 总量直接累计 CPA 的 `total_tokens`。输入、输出、推理、缓存读取/写入改为指标卡；不同协议的包含关系不同，不能把这些数字直接相加。OpenAI/Codex 输入包含缓存、输出包含推理；Anthropic 缓存独立；Gemini 推理独立。未上报或异常的上游值不能由插件补全。活动热力图及其专属统计、Token 分布图已删除。
- 缓存命中率是有效缓存读取 Token / 有效提示 Token，并非命中请求数占比。OpenAI/Codex 提示量取输入，Anthropic 取输入 + 缓存读取 + 缓存写入。兼容旧 `cached_tokens` 时不会把 Anthropic 的缓存写入当成命中；缺失提示量、负值或读取量大于提示量的记录不参与比例。`cache_prompt_tokens` 给出有效分母；自定义渠道仍依赖 CPA 元数据识别协议。
- 平均响应和 P50/P95/P99 仅使用大于 0 的上游执行耗时，保留失败请求。它不是客户端端到端耗时。`latency_samples` 是有效样本数。
- 平均首字仅使用流式且 `0 < ttft_ms <= latency_ms` 的样本（含有有效计时的失败请求），`ttft_samples` 给出数量。CPA 的部分通道采首个内容事件，部分采首个响应字节，不能承诺为严格首文字 Token。明细非流式、缺失和矛盾计时显示 `—`，原始值仍保留。
- TPS 仅采用成功流式、正输出、有效首字且生成窗口 `latency_ms - ttft_ms >= 3000` 的样本。明细为 `output_tokens × 1000 / (latency_ms - ttft_ms)`；总览与维度为同一批有效样本的 `SUM(output_tokens) × 1000 / SUM(latency_ms - ttft_ms)`，按时间加权。至少三秒的窗口可减轻短调用受缓冲和计时精度影响造成的尖峰，但会让更短的明细显示 `—`。`tps_samples` 给出有效样本数，分组新增 `avg_output_tps` 与 `tps_samples`。这是基于 CPA 观测窗口的估算，受不同计时起点、缓冲及协议输出口径影响，并非模型原生解码速度；不从缺失首字的记录猜测 TPS。
- 无有效样本的延迟、TPS、命中率显示 `—`，真实零命中保留 `0.0%`。所有模型均无匹配价格时成本显示 `—`，有匹配的成本为按目录价估算的已覆盖部分，提示匹配覆盖度。模型分组按模型/供应商计价；自定义渠道缺少可识别的协议标签时，缓存与推理的计价口径仍可能有偏差，不代表实际账单。

## 开发环境配置

前置要求：

- Go 1.26.10+（需 CGO，装有 GCC 或 Clang）
- Node.js 24+ / pnpm 12+

```bash
./build.sh                              # 打包前端并编译动态库
go test ./...                           # 后端测试
cd web && pnpm install --frozen-lockfile && pnpm run dev  # 单独调试前端
```

前端始终同源调用插件接口，`?api_base=` 不再生效。开发时访问 `http://127.0.0.1:5173`，Vite 仅监听本机，并将插件管理接口转发到 `http://127.0.0.1:8317`，不跟随上游重定向。远程 CPA 可先用 SSH 将其端口转发到本机 8317；不要将开发服务器暴露到公网。

安全回归：在 `web/` 中执行 `pnpm test`；后端执行 `go test -race ./internal/...`。测试仅使用合成密钥和本地 HTTP 服务，不连接生产 CPA。

`range=all` 的聚合基准位于 `internal/storage/summary_benchmark_test.go`，使用固定的 1 万和 10 万条合成记录，分别测完整兼容汇总、概览重算、首页强制刷新和首页缓存命中。建库、批量写入及 WAL checkpoint 均在计时外；输出查询耗时、每次分配字节数和分配次数。可用 `go test ./internal/storage -run '^$' -bench '^BenchmarkSummaryAll$' -benchmem -count=5 -cpu=1` 重复比较同机同版本结果。缓存命中只反映复用成本，不能代替冷汇总或重算数据。

前端技术栈：React 19、TypeScript、Vite、Tailwind CSS v4、Base UI、Recharts。

## 构建与部署

### 插件商店安装

在 CPA 中添加本仓库的插件源，然后在管理中心插件商店选择该来源的 `CPA Usage Stats` 安装。官方源可能也包含同名插件，不能用官方源替代此 fork 源：

```yaml
plugins:
  enabled: true
  dir: "plugins"
  store-sources:
    - "https://raw.githubusercontent.com/lonnnnnng/cpa-usage-stats/main/plugin-store/registry.json"
```

### 手动安装

当前 Release 流水线仅构建 Linux ARM64 安装包。请从 [本 fork 的 Releases](https://github.com/lonnnnnng/cpa-usage-stats/releases) 下载 `cpa-usage-stats_<版本>_linux_arm64.zip`，先按 `checksums.txt` 校验，再解压得到 `cpa-usage-stats.so`，放入 CPA 的 `plugins` 目录。Docker 部署时，把动态库放进映射的插件目录。手动安装不建立商店来源记录；需要以后在商店更新时，优先使用上面的插件源安装。

```bash
mkdir -p /path/to/cliproxyapi/plugins
cp cpa-usage-stats.so /path/to/cliproxyapi/plugins/
```

### 配置

```yaml
plugins:
  enabled: true
  dir: "plugins"
  configs:
    cpa-usage-stats:
      enabled: true
      priority: 10
      db_path: "plugins/cpa-usage-stats/usage.db" # SQLite 数据库路径，相对 CPA 工作目录
      batch_size: 100                             # 批量写入条数阈值
      flush_interval_ms: 1000                     # 批量写入最长缓冲时间（毫秒）
      channel_size: 10000                         # 内存队列容量，写满会丢弃新记录
      retention_days: 90                          # 历史保留天数，0 为永久
      exclude_models: []                          # 不记录的模型或别名
      dashboard_path: "/dashboard"                # 看板资源路径
      dashboard_title: "用量统计"                  # 管理中心菜单名称
```

### 本地打包

```bash
./scripts/package-release.sh 0.6.3
```

产物写入 `release-dist/`，包含平台压缩包与 `checksums.txt`。

工作流仅手动触发：普通分支推送、标签推送和 Pull Request 都不会自动启动 CI 或 Release。明确发版时，在 GitHub Actions 只手动运行一次 Release，并选择对应的 `v*` 版本标签；Release 内部会完成构建检查并发布 Linux ARM64 安装包。CI 保留为单独的手动检查入口，不随日常提交或发版重复触发。

### 使用

在管理中心插件列表点击「用量统计」，或直接访问：

```text
http://127.0.0.1:8317/v0/resource/plugins/cpa-usage-stats/dashboard
```

- 看板通过插件管理接口（`/v0/management/plugins/cpa-usage-stats/*`，需管理密钥）读取数据。
- 管理密钥按以下顺序解析：本插件保存的（`localStorage`）→ cpa-dashboard 面板保存的 → 官方管理中心保存的。
- 都读不到时看板照常渲染但不发请求，点击右上角「管理密钥」输入即可。
- CPA 对同一 IP 连续 5 次认证失败会临时封禁约 30 分钟，因此缺少密钥时看板不会尝试请求。

### Docker

```yaml
services:
  cli-proxy-api:
    image: ghcr.io/router-for-me/cliproxyapi:latest
    volumes:
      - ./plugins:/app/plugins
      - ./config.yaml:/app/config.yaml
    ports:
      - "8317:8317"
```

把动态库放到 `./plugins` 后重启容器即可。

## 开源许可证

[AGPL-3.0](LICENSE)
