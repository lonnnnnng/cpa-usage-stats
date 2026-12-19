package plugin

import (
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"cpa-usage-stats/internal/config"
	"cpa-usage-stats/internal/handler"
	"cpa-usage-stats/internal/model"
	"cpa-usage-stats/internal/storage"
	"cpa-usage-stats/internal/worker"
)

// Version is injected at build time: -ldflags "-X cpa-usage-stats/internal/plugin.Version=1.2.3".
var Version = "dev"

// 作者：long。schema 13 可省略不参与测量的重复请求体，流式逐块只接收当前响应数据。
const rpcSchema = 13

// Instance is the singleton plugin instance.
type Instance struct {
	mu                sync.RWMutex
	cfg               config.Config
	store             *storage.Storage
	worker            *worker.Worker
	htmlContent       []byte
	transferCaptureMu sync.Mutex
	transferCaptures  map[string]transferCapture
	transferByTrace   map[string]transferTraceKey
	transferByRequest map[string]transferRequestKey
	transferChecks    uint64
}

var (
	pluginInstance *Instance
	once           sync.Once
)

// GetInstance returns the singleton plugin instance.
func GetInstance() *Instance {
	once.Do(func() {
		pluginInstance = &Instance{}
	})
	return pluginInstance
}

// SetEmbeddedHTML sets the dashboard HTML for the plugin.
func (p *Instance) SetEmbeddedHTML(html []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.htmlContent = html
}

// HandleCall routes incoming C ABI method calls.
func (p *Instance) HandleCall(method string, payload []byte) ([]byte, error) {
	switch method {
	case "plugin.register", "plugin.reconfigure":
		// The host validates both replies identically: a reconfigure reply
		// without metadata/capabilities drops the plugin from the runtime.
		return p.handleRegister(payload)
	case "plugin.quiesce":
		p.handleQuiesce()
		return okEnvelope(struct{}{})
	case "plugin.shutdown":
		p.handleShutdown()
		return okEnvelope(struct{}{})
	case "usage.handle":
		return p.handleUsage(payload)
	case "request.intercept_before":
		return okEnvelope(requestInterceptResponse{})
	case "request.intercept_after":
		return p.handleRequestInterceptAfter(payload)
	case "response.intercept_after":
		return p.handleResponseIntercept(payload)
	case "response.intercept_stream_chunk":
		return p.handleStreamChunkIntercept(payload)
	case "management.register":
		return p.handleManagementRegister()
	case "management.handle":
		return p.handleManagementHandle(payload)
	default:
		return errorEnvelope("unknown_method", "unknown method: "+method), nil
	}
}

type registerRequest struct {
	ConfigYAML    []byte `json:"config_yaml"`
	SchemaVersion uint32 `json:"schema_version"`
}

type registerResponse struct {
	SchemaVersion uint32           `json:"schema_version"`
	Metadata      metadataResponse `json:"metadata"`
	Capabilities  map[string]bool  `json:"capabilities"`
}

type metadataResponse struct {
	Name             string            `json:"Name"`
	Version          string            `json:"Version"`
	Author           string            `json:"Author"`
	GitHubRepository string            `json:"GitHubRepository"`
	Logo             string            `json:"Logo"`
	ConfigFields     []configFieldInfo `json:"ConfigFields"`
}

type configFieldInfo struct {
	Name        string `json:"Name"`
	Type        string `json:"Type"`
	Default     any    `json:"Default,omitempty"`
	Description string `json:"Description"`
}

var configFields = []configFieldInfo{
	{
		Name:        "db_path",
		Type:        "string",
		Default:     "plugins/cpa-usage-stats/usage.db",
		Description: "SQLite 数据库路径，相对 CLIProxyAPI 工作目录",
	},
	{Name: "batch_size", Type: "integer", Default: 100, Description: "批量写入条数阈值"},
	{Name: "flush_interval_ms", Type: "integer", Default: 1000, Description: "批量写入最长间隔毫秒数"},
	{Name: "channel_size", Type: "integer", Default: 10000, Description: "内存缓冲队列容量，满了会丢弃新记录"},
	{Name: "retention_days", Type: "integer", Default: 90, Description: "数据保留天数，0 为永久保存"},
	{Name: "exclude_models", Type: "array", Default: []string{}, Description: "不记录的模型或别名列表"},
	{Name: "dashboard_path", Type: "string", Default: "/dashboard", Description: "看板资源路径"},
	{Name: "dashboard_title", Type: "string", Default: "用量统计", Description: "管理中心菜单名称"},
}

func (p *Instance) handleRegister(payload []byte) ([]byte, error) {
	var req registerRequest
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &req); err != nil {
			return errorEnvelope("invalid_request", err.Error()), nil
		}
	}
	cfg, err := config.Parse(req.ConfigYAML)
	if err != nil {
		return errorEnvelope("invalid_config", err.Error()), nil
	}
	if err := p.apply(cfg); err != nil {
		log.Printf("[cpa-usage-stats] open storage %s failed: %v", cfg.DBPath, err)
		return errorEnvelope("storage_unavailable", err.Error()), nil
	}

	return okEnvelope(registerResponse{
		// 作者：long。旧宿主沿用至少 schema 6 的管理接口契约，新宿主才启用 schema 13 的请求体省略。
		SchemaVersion: min(max(req.SchemaVersion, 6), rpcSchema),
		Metadata: metadataResponse{
			Name:             "cpa-usage-stats",
			Version:          Version,
			Author:           "tom2almighty",
			GitHubRepository: "https://github.com/lonnnnnng/cpa-usage-stats",
			Logo:             "https://raw.githubusercontent.com/lonnnnnng/cpa-usage-stats/main/assets/logo.svg",
			ConfigFields:     configFields,
		},
		Capabilities: map[string]bool{
			"usage_plugin":                                    true,
			"management_api":                                  true,
			"request_interceptor":                             true,
			"response_interceptor":                            true,
			"response_stream_interceptor":                     true,
			"request_interceptor_omit_body_before":            true,
			"response_interceptor_omit_request_bodies":        true,
			"stream_chunk_omit_request_bodies_on_header_init": true,
		},
	})
}

// apply swaps in cfg. Storage is reopened only when db_path changes; the
// worker is always restarted so batch/retention/exclude settings take effect.
func (p *Instance) apply(cfg config.Config) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.worker != nil {
		p.worker.Stop()
		p.worker = nil
	}
	if p.store == nil || cfg.DBPath != p.cfg.DBPath {
		// 作者：long。同库重配置保留正在执行的字节累计，换库时才切断旧记录关联。
		p.transferCaptureMu.Lock()
		p.transferCaptures = make(map[string]transferCapture)
		p.transferByTrace = make(map[string]transferTraceKey)
		p.transferByRequest = make(map[string]transferRequestKey)
		p.transferCaptureMu.Unlock()
		if p.store != nil {
			_ = p.store.Close()
			p.store = nil
		}
		if err := cfg.EnsureDir(); err != nil {
			return err
		}
		store, err := storage.New(cfg.DBPath)
		if err != nil {
			return err
		}
		p.store = store
		log.Printf("[cpa-usage-stats] storage opened at %s", cfg.DBPath)
	}
	p.cfg = cfg
	p.store.InvalidateOverview()
	p.worker = worker.New(cfg, p.store)
	return nil
}

func (p *Instance) handleUsage(payload []byte) ([]byte, error) {
	var record model.UsageRecord
	if err := json.Unmarshal(payload, &record); err != nil {
		return errorEnvelope("invalid_usage_record", err.Error()), nil
	}

	// Enqueue never blocks, so holding the read lock keeps records from
	// landing in a worker that apply is stopping.
	p.mu.RLock()
	defer p.mu.RUnlock()
	// 作者：long。拒收必须让宿主知道，外部投递方和重载重放才能重试；成功只表示已进入异步队列。
	if p.worker == nil {
		return errorEnvelope("usage_unavailable", "usage worker is not accepting records"), nil
	}
	if p.worker.Excludes(record) {
		return okEnvelope(struct{}{})
	}
	p.transferCaptureMu.Lock()
	now := time.Now()
	p.ensureTransferIndexes()
	p.maybePruneTransferCaptures(now)
	captureKey := p.resolveUsageCaptureKey(record)
	captured, hasCapture := p.transferCaptures[captureKey]
	if hasCapture && (!captured.usageSeen || captured.usageRequestID == record.RequestID) {
		record.RequestBodyBytes = cloneInt64(captured.requestBodyBytes, captured.requestKnown)
		record.ResponseBodyBytes = cloneInt64(captured.responseBodyBytes, captured.responseKnown)
	}
	if !p.worker.Enqueue(record) {
		p.transferCaptureMu.Unlock()
		return errorEnvelope("usage_queue_full", "usage queue is full"), nil
	}
	if record.RequestID != "" {
		if !hasCapture {
			captured = p.getTransferCapture(captureKey, now)
		}
		if !captured.usageSeen {
			captured.usageSeen = true
			captured.usageRequestID = record.RequestID
		}
		captured.traceID = record.TraceID
		captured.model = record.Model
		captured.updatedAt = now
		p.transferCaptures[captureKey] = captured
		p.indexUsageCapture(captureKey, record)
	}
	p.transferCaptureMu.Unlock()

	return okEnvelope(struct{}{})
}

func (p *Instance) handleManagementRegister() ([]byte, error) {
	p.mu.RLock()
	cfg := p.cfg
	p.mu.RUnlock()

	return okEnvelope(model.ManagementRegistrationResponse{
		Resources: []model.ResourceRoute{{
			Path:        cfg.DashboardPath,
			Menu:        cfg.DashboardTitle,
			Description: "请求量、Token 用量与调用明细",
		}},
		Routes: []model.ManagementRoute{
			{Method: http.MethodGet, Path: handler.APIBasePath + "/summary", Description: "用量聚合统计"},
			{Method: http.MethodGet, Path: handler.APIBasePath + "/records", Description: "调用明细分页"},
			{Method: http.MethodPost, Path: handler.APIBasePath + "/records/clear", Description: "清理当前筛选结果"},
			{Method: http.MethodGet, Path: handler.APIBasePath + "/options", Description: "筛选下拉选项"},
			{Method: http.MethodGet, Path: handler.APIBasePath + "/stats", Description: "运行时计数（丢弃记录、队列压力）"},
			{Method: http.MethodGet, Path: handler.APIBasePath + "/storage", Description: "数据库空间占用"},
			{Method: http.MethodPost, Path: handler.APIBasePath + "/storage/reclaim", Description: "回收数据库空间"},
			{Method: http.MethodPost, Path: handler.APIBasePath + "/storage/clear", Description: "按时间范围清理用量数据"},
		},
	})
}

// handleQuiesce drains buffered records into storage before a hot reload
// replaces this plugin instance. Storage stays open for the host's shutdown.
func (p *Instance) handleQuiesce() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.worker != nil {
		p.worker.Stop()
		p.worker = nil
	}
	log.Printf("[cpa-usage-stats] quiesced: buffered usage records flushed")
}

func (p *Instance) handleManagementHandle(payload []byte) ([]byte, error) {
	var req model.ManagementRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return errorEnvelope("invalid_management_request", err.Error()), nil
	}

	// 清理前先独占实例并停止 worker，确保已排队记录全部落盘后再删除，
	// 避免清理刚结束又被异步写回。清理完成后立即恢复 worker。作者：long
	if req.Path == handler.APIBasePath+"/storage/clear" || req.Path == handler.APIBasePath+"/records/clear" {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.worker != nil {
			p.worker.Stop()
			p.worker = nil
		}
		response := p.handleManagementLocked(req)
		p.worker = worker.New(p.cfg, p.store)
		return okEnvelope(response)
	}

	p.mu.RLock()
	defer p.mu.RUnlock()
	return okEnvelope(p.handleManagementLocked(req))
}

// handleManagementLocked 由持有实例读锁的调用方执行，防止查询期间数据库被替换关闭。作者：long。
func (p *Instance) handleManagementLocked(req model.ManagementRequest) model.ManagementResponse {
	// 作者：long。在已有读锁内取得快照，避免写者排队时统计回调递归 RLock 形成循环等待；
	// 查询结束前仍持有外层读锁，保证重配置不会提前关闭正在使用的数据库。
	var stats model.RuntimeStats
	if p.worker != nil {
		stats = p.worker.Stats()
	}
	return handler.Handle(p.store, p.htmlContent, req, p.cfg.RetentionDays, stats)
}

func (p *Instance) handleShutdown() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.worker != nil {
		p.worker.Stop()
		p.worker = nil
	}
	if p.store != nil {
		_ = p.store.Close()
		p.store = nil
	}
	log.Printf("[cpa-usage-stats] shutdown completed")
}

func okEnvelope(result any) ([]byte, error) {
	resBytes, err := json.Marshal(result)
	if err != nil {
		return errorEnvelope("marshal_error", err.Error()), nil
	}
	return json.Marshal(model.Envelope{OK: true, Result: resBytes})
}

func errorEnvelope(code, message string) []byte {
	raw, _ := json.Marshal(model.Envelope{
		OK:    false,
		Error: &model.EnvelopeError{Code: code, Message: message},
	})
	return raw
}
