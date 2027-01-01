package plugin

import (
	"log"
	"net/http"
	"sync"
	"time"

	"cpa-usage-stats/internal/config"
	"cpa-usage-stats/internal/handler"
	"cpa-usage-stats/internal/model"
	"cpa-usage-stats/internal/storage"
	"cpa-usage-stats/internal/worker"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	wire "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2"
)

// Version is injected at build time: -ldflags "-X cpa-usage-stats/internal/plugin.Version=1.2.3".
var Version = "dev"

// 作者：long。插件协商到 schema 16，但只声明已实现的能力，不开启可选的会话绑定接口。
const rpcSchema = 16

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

// HandleV2 routes CPA ABI v2 calls using typed records and binary frame segments.
func (p *Instance) HandleV2(call *wire.Call) (*wire.Result, error) {
	if call == nil {
		return nil, pluginabi.NewError("invalid_request", "plugin call is required")
	}
	switch call.Method() {
	case "plugin.register", "plugin.reconfigure":
		var req registerRequest
		if err := call.Decode(&req); err != nil {
			return nil, pluginabi.NewError("invalid_request", err.Error())
		}
		result, err := p.handleRegister(req)
		if err != nil {
			return nil, err
		}
		return &wire.Result{Data: result}, nil
	case "plugin.quiesce":
		p.handleQuiesce()
		return nil, nil
	case "usage.handle":
		var record model.UsageRecord
		if err := call.Decode(&record); err != nil {
			return nil, pluginabi.NewError("invalid_usage_record", err.Error())
		}
		if err := p.handleUsage(record); err != nil {
			return nil, err
		}
		return &wire.Result{Data: struct{}{}}, nil
	case "request.intercept_before":
		return &wire.Result{Data: requestInterceptResponse{}}, nil
	case "request.intercept_after":
		var req requestInterceptAfterRequest
		// 作者：long。请求正文只用于读取长度，借用 segment 可避免将大正文复制进插件堆。
		if err := call.Borrow(&req); err != nil {
			return nil, pluginabi.NewError("invalid_request", err.Error())
		}
		p.handleRequestInterceptAfter(req)
		return &wire.Result{Data: requestInterceptResponse{}}, nil
	case "response.intercept_after":
		var req responseInterceptRequest
		// 作者：long。响应正文只在当前调用中取长度，不保留回调结束即失效的借用数据。
		if err := call.Borrow(&req); err != nil {
			return nil, pluginabi.NewError("invalid_request", err.Error())
		}
		p.handleResponseIntercept(req)
		return &wire.Result{Data: responseInterceptResponse{}}, nil
	case "response.intercept_stream_chunk":
		var req streamChunkInterceptRequest
		// 作者：long。流块可能很大，插件只累计每块的长度，因此无需复制 segment。
		if err := call.Borrow(&req); err != nil {
			return nil, pluginabi.NewError("invalid_request", err.Error())
		}
		p.handleStreamChunkIntercept(req)
		return &wire.Result{Data: streamChunkInterceptResponse{}}, nil
	case "management.register":
		return &wire.Result{Data: p.handleManagementRegister()}, nil
	case "management.handle":
		var req model.ManagementRequest
		// 作者：long。管理调用同步完成，借用 Body segment 可避免额外复制，响应由 handler 独立生成。
		if err := call.Borrow(&req); err != nil {
			return nil, pluginabi.NewError("invalid_management_request", err.Error())
		}
		return &wire.Result{Data: p.handleManagementHandle(req)}, nil
	default:
		return nil, pluginabi.NewError("unknown_method", "unknown plugin method: "+call.Method())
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

func (p *Instance) handleRegister(req registerRequest) (registerResponse, error) {
	cfg, err := config.Parse(req.ConfigYAML)
	if err != nil {
		return registerResponse{}, pluginabi.NewError("invalid_config", err.Error())
	}
	if err := p.apply(cfg); err != nil {
		log.Printf("[cpa-usage-stats] open storage %s failed: %v", cfg.DBPath, err)
		return registerResponse{}, pluginabi.NewError("storage_unavailable", err.Error())
	}

	return registerResponse{
		// 作者：long。只公布宿主实际提供且插件实现的 schema 版本上限。
		SchemaVersion: min(req.SchemaVersion, rpcSchema),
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
	}, nil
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

func (p *Instance) handleUsage(record model.UsageRecord) error {
	// Enqueue never blocks, so holding the read lock keeps records from
	// landing in a worker that apply is stopping.
	p.mu.RLock()
	defer p.mu.RUnlock()
	// 作者：long。拒收必须让宿主知道，外部投递方和重载重放才能重试；成功只表示已进入异步队列。
	if p.worker == nil {
		return pluginabi.NewError("usage_unavailable", "usage worker is not accepting records")
	}
	if p.worker.Excludes(record) {
		return nil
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
		return pluginabi.NewError("usage_queue_full", "usage queue is full")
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

	return nil
}

func (p *Instance) handleManagementRegister() model.ManagementRegistrationResponse {
	p.mu.RLock()
	cfg := p.cfg
	p.mu.RUnlock()

	return model.ManagementRegistrationResponse{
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
	}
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

func (p *Instance) handleManagementHandle(req model.ManagementRequest) model.ManagementResponse {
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
		return response
	}

	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.handleManagementLocked(req)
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

// HandleShutdown is called from the ABI v2 function table when CPA unloads the plugin.
func (p *Instance) HandleShutdown() {
	p.handleShutdown()
}
