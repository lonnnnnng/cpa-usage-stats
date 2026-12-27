package storage

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"cpa-usage-stats/internal/model"
	"cpa-usage-stats/internal/timezone"
)

const (
	// schemaVersion is the table layout this build writes. Adding a column or
	// an index does NOT require a bump: ensureSchema applies those additively on
	// every open. Bump it only for a change ALTER TABLE cannot express (column
	// type or meaning, dropping a column). A database reporting a higher version
	// than this constant was written by a newer plugin and is refused rather
	// than silently rebuilt.
	schemaVersion = 2
	// Upstream error pages can be large HTML documents; keep enough to debug.
	maxFailureBody = 4 << 10
	// Response headers for failed requests; filtered and capped to avoid database bloat.
	maxFailureHeaders = 2 << 10
	// Extracted error type strings are short identifiers (rate_limit_error).
	maxErrorType = 64
)

// 作者：long。失败响应头按诊断用途白名单保存，不能因上游自定义凭据头名称而落库敏感值。
var safeFailureHeaders = map[string]struct{}{
	"content-type": {}, "retry-after": {},
	"request-id": {}, "x-request-id": {}, "x-correlation-id": {}, "cf-ray": {},
	"openai-request-id": {}, "anthropic-request-id": {},
	"ratelimit-limit": {}, "ratelimit-remaining": {}, "ratelimit-reset": {},
	"x-ratelimit-limit-requests": {}, "x-ratelimit-remaining-requests": {}, "x-ratelimit-reset-requests": {},
	"x-ratelimit-limit-tokens": {}, "x-ratelimit-remaining-tokens": {}, "x-ratelimit-reset-tokens": {},
}

// These expressions normalize the two cache counter layouts emitted by CPA:
// OpenAI-compatible records include cache reads inside input_tokens, whereas
// Anthropic records keep uncached input, cache reads, and cache writes apart.
// 作者：long
const (
	// 作者：long。CPA 的 Anthropic 旧 cached_tokens 在只写缓存时等于写入量，不能回退为命中量。
	effectiveCacheReadSQL = "CASE WHEN cache_read_tokens != 0 THEN cache_read_tokens WHEN " + anthropicCacheSQL + " AND cache_creation_tokens > 0 THEN 0 ELSE cached_tokens END"
	anthropicCacheSQL     = "(INSTR(LOWER(COALESCE(provider, '')), 'anthropic') > 0 OR INSTR(LOWER(COALESCE(provider, '')), 'claude') > 0 OR INSTR(LOWER(COALESCE(executor_type, '')), 'anthropic') > 0 OR INSTR(LOWER(COALESCE(executor_type, '')), 'claude') > 0 OR INSTR(LOWER(COALESCE(source, '')), 'anthropic') > 0 OR INSTR(LOWER(COALESCE(source, '')), 'claude') > 0)"
	cachePromptSQL        = "CASE WHEN " + anthropicCacheSQL + " THEN input_tokens + (" + effectiveCacheReadSQL + ") + cache_creation_tokens ELSE input_tokens END"
)

// errorTypeKeys are the JSON paths upstream APIs use for a machine-readable
// error identifier, in priority order.
var errorTypeKeys = []string{
	"$.error.type",
	"$.error.code",
	"$.response.error.type",
	"$.response.error.code",
	"$.interaction.error.type",
	"$.interaction.error.code",
	"$.type",
	"$.code",
}

// 作者：long。Google没有字符串错误码时才以状态文本兜底，保留原有错误类型优先级。
var errorStatusKeys = []string{
	"$.error.status",
	"$.response.error.status",
	"$.interaction.error.status",
	"$.status",
}

// extractErrorType pulls a short machine-readable error identifier out of an
// upstream failure body. Upstream error shapes vary (OpenAI/Anthropic nest it
// under "error", Google RPC uses numeric error.code + error.status + details[],
// Azure keeps it flat), so several paths are probed.
// 数组只挑带结构化错误信息的帧，避免前置成功帧的 type 覆盖后续错误。作者：long。
func extractErrorType(body string) string {
	trimmed := strings.TrimSpace(body)
	switch {
	case strings.HasPrefix(trimmed, "{"):
		var parsed map[string]any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
			return ""
		}
		return extractErrorTypeFromObject(parsed)
	case strings.HasPrefix(trimmed, "["):
		var items []any
		if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
			return ""
		}
		for _, item := range items {
			object, ok := item.(map[string]any)
			if !ok || !hasNonEmptyErrorObject(object) {
				continue
			}
			if errorType := extractErrorTypeFromObject(object); errorType != "" {
				return errorType
			}
		}
		return ""
	default:
		return ""
	}
}

func extractErrorTypeFromObject(parsed map[string]any) string {
	for _, path := range errorTypeKeys {
		value, ok := resolveString(parsed, strings.Split(strings.TrimPrefix(path, "$."), "."))
		if !ok || value == "" {
			continue
		}
		return value[:min(len(value), maxErrorType)]
	}
	if reason := extractGoogleErrorReason(parsed); reason != "" {
		return reason[:min(len(reason), maxErrorType)]
	}
	for _, path := range errorStatusKeys {
		value, ok := resolveString(parsed, strings.Split(strings.TrimPrefix(path, "$."), "."))
		if !ok || value == "" {
			continue
		}
		return value[:min(len(value), maxErrorType)]
	}
	return ""
}

func hasNonEmptyErrorObject(parsed map[string]any) bool {
	for _, errObj := range []map[string]any{
		asMap(parsed["error"]),
		asMap(asMap(parsed["response"])["error"]),
		asMap(asMap(parsed["interaction"])["error"]),
	} {
		if len(errObj) == 0 {
			continue
		}
		for _, key := range []string{"type", "status", "message"} {
			if value, ok := errObj[key].(string); ok && strings.TrimSpace(value) != "" {
				return true
			}
		}
		switch code := errObj["code"].(type) {
		case string:
			if strings.TrimSpace(code) != "" {
				return true
			}
		case float64:
			if code != 0 {
				return true
			}
		}
		if details, ok := errObj["details"].([]any); ok && len(details) > 0 {
			return true
		}
	}
	if details, ok := parsed["details"].([]any); ok && len(details) > 0 {
		return true
	}
	return false
}

func asMap(value any) map[string]any {
	object, _ := value.(map[string]any)
	return object
}

// 作者：long。优先提取Google ErrorInfo的具体原因，让封禁、权限和配额失败可按原因分组。
func extractGoogleErrorReason(parsed map[string]any) string {
	var detailSlices [][]any
	for _, errObj := range []map[string]any{
		asMap(parsed["error"]),
		asMap(asMap(parsed["response"])["error"]),
		asMap(asMap(parsed["interaction"])["error"]),
	} {
		if details, ok := errObj["details"].([]any); ok {
			detailSlices = append(detailSlices, details)
		}
	}
	if details, ok := parsed["details"].([]any); ok {
		detailSlices = append(detailSlices, details)
	}
	fallback := ""
	for _, details := range detailSlices {
		for _, item := range details {
			detail, ok := item.(map[string]any)
			if !ok {
				continue
			}
			reason, _ := detail["reason"].(string)
			reason = strings.TrimSpace(reason)
			if reason == "" {
				continue
			}
			if typ, _ := detail["@type"].(string); strings.HasSuffix(typ, "google.rpc.ErrorInfo") {
				return reason
			}
			if fallback == "" {
				fallback = reason
			}
		}
	}
	return fallback
}

// resolveString walks a parsed JSON object along path segments.
func resolveString(current any, segments []string) (string, bool) {
	for _, segment := range segments {
		object, ok := current.(map[string]any)
		if !ok {
			return "", false
		}
		current, ok = object[segment]
		if !ok {
			return "", false
		}
	}
	value, ok := current.(string)
	return strings.TrimSpace(value), ok
}

func serializeFailureHeaders(failed bool, headers http.Header) string {
	if !failed || len(headers) == 0 {
		return ""
	}
	filtered := make(map[string][]string)
	for k, vals := range headers {
		name := http.CanonicalHeaderKey(strings.TrimSpace(k))
		if _, ok := safeFailureHeaders[strings.ToLower(name)]; !ok {
			continue
		}
		cleanVals := make([]string, 0, len(vals))
		for _, v := range vals {
			if len(v) > 256 {
				v = v[:256] + "..."
			}
			cleanVals = append(cleanVals, v)
		}
		filtered[name] = append(filtered[name], cleanVals...)
	}
	if len(filtered) == 0 {
		return ""
	}
	b, err := json.Marshal(filtered)
	if err != nil || len(b) > maxFailureHeaders {
		return ""
	}
	return string(b)
}

// normalizeHTTPStatusCode 只保留 CPA 明确提供的标准 HTTP 状态码，避免把
// 上游 SDK 的内部错误编号误标成 HTTP 状态并进入筛选项。作者：long
func normalizeHTTPStatusCode(value int) int {
	if value >= 100 && value <= 599 {
		return value
	}
	return 0
}

// Storage handles SQLite persistent storage.
type Storage struct {
	db           *sql.DB
	dbPath       string
	mu           sync.RWMutex
	optionsMu    sync.RWMutex
	optionsCache *model.OptionsResponse
	cacheOnce    sync.Once
	cacheState   *overviewCache
}

// New creates and initializes a SQLite storage instance.
func New(dbPath string) (*Storage, error) {
	// WAL + NORMAL sync for write throughput. SQLite rows are legacy UTC wall
	// text; parsing them as UTC keeps results independent of the server locale.
	dsn := fmt.Sprintf("%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_timezone=UTC", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite db: %w", err)
	}

	// Connection pool tuning for embedded SQLite
	db.SetMaxOpenConns(1) // Single writer safe for WAL
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	s := &Storage{db: db, dbPath: dbPath}
	if err := s.ensureSchema(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init sqlite schema: %w", err)
	}

	return s, nil
}

// Close closes the underlying database.
func (s *Storage) Close() error {
	// 作者：long。先取消并等待后台构建，再关闭数据库，避免旧实例的刷新越过换库边界。
	s.overviewCache().close()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

// tableColumns is the full usage_records layout in creation order, and the
// single source of truth for it. ensureSchema creates the table from this list
// and appends any column a pre-existing table lacks, so adding a field is a
// one-line change here. A column added later must be nullable or carry a
// DEFAULT: SQLite refuses ALTER TABLE ADD COLUMN for NOT NULL without default.
var tableColumns = []struct{ name, ddl string }{
	{"id", "INTEGER PRIMARY KEY AUTOINCREMENT"},
	{"request_id", "TEXT NOT NULL"},
	{"trace_id", "TEXT"},
	{"selection_id", "TEXT"},
	{"session_id", "TEXT"},
	{"parent_session_id", "TEXT"},
	{"provider", "TEXT"},
	{"base_url", "TEXT"},
	{"executor_type", "TEXT"},
	{"model", "TEXT"},
	{"response_model", "TEXT"},
	{"alias", "TEXT"},
	{"api_key", "TEXT"},
	{"is_native_key", "INTEGER NOT NULL DEFAULT 0"},
	{"access_provider", "TEXT"},
	{"auth_id", "TEXT"},
	{"auth_index", "TEXT"},
	{"account_id", "TEXT"},
	{"auth_type", "TEXT"},
	{"source", "TEXT"},
	{"reasoning_effort", "TEXT"},
	{"service_tier", "TEXT"},
	{"effective_service_tier", "TEXT"},
	{"response_service_tier", "TEXT"},
	{"stream", "INTEGER NOT NULL DEFAULT 0"},
	{"generate", "INTEGER NOT NULL DEFAULT 1"},
	{"requested_at", "DATETIME NOT NULL"},
	{"latency_ms", "INTEGER NOT NULL DEFAULT 0"},
	{"ttft_ms", "INTEGER NOT NULL DEFAULT 0"},
	{"failed", "INTEGER NOT NULL DEFAULT 0"},
	{"status_code", "INTEGER NOT NULL DEFAULT 0"},
	{"error_type", "TEXT"},
	{"failure_body", "TEXT"},
	{"response_headers", "TEXT"},
	{"input_tokens", "INTEGER NOT NULL DEFAULT 0"},
	{"output_tokens", "INTEGER NOT NULL DEFAULT 0"},
	{"reasoning_tokens", "INTEGER NOT NULL DEFAULT 0"},
	{"cached_tokens", "INTEGER NOT NULL DEFAULT 0"},
	{"cache_read_tokens", "INTEGER NOT NULL DEFAULT 0"},
	{"cache_creation_tokens", "INTEGER NOT NULL DEFAULT 0"},
	{"total_tokens", "INTEGER NOT NULL DEFAULT 0"},
	// 作者：long。只追加可空列，历史记录不补零，升级及回退都保留原有统计。
	{"cache_creation_5m_tokens", "INTEGER"},
	{"cache_creation_1h_tokens", "INTEGER"},
	{"text_input_tokens", "INTEGER"},
	{"image_input_tokens", "INTEGER"},
	{"audio_input_tokens", "INTEGER"},
	{"video_input_tokens", "INTEGER"},
	{"file_input_tokens", "INTEGER"},
	{"cached_text_tokens", "INTEGER"},
	{"cached_image_tokens", "INTEGER"},
	{"cached_audio_tokens", "INTEGER"},
	{"text_output_tokens", "INTEGER"},
	{"image_output_tokens", "INTEGER"},
	{"audio_output_tokens", "INTEGER"},
	// 作者：long。空值表示旧记录或 CPA hook 未采集；升级时不伪造历史传输量。
	{"request_body_bytes", "INTEGER"},
	{"response_body_bytes", "INTEGER"},
	// 作者：long。CPA 按请求提供的非 Token 计量值以 JSON 保存，旧记录保持 NULL。
	{"measurements", "TEXT"},
}

// tableIndexes are applied on every open. requested_at leads every range query;
// the composites cover the common "recent failures" and "group by model within
// a range" access patterns.
var tableIndexes = []string{
	// 作者：long。保留历史重复行，非唯一索引用于阻止后续重放重复计费，不会因旧数据重复而升级失败。
	`CREATE INDEX IF NOT EXISTS idx_usage_request_id ON usage_records(request_id)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_requested_at ON usage_records(requested_at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_model ON usage_records(model, requested_at)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_provider ON usage_records(provider, requested_at)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_api_key ON usage_records(api_key, requested_at)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_session ON usage_records(session_id)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_trace ON usage_records(trace_id, requested_at)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_selection ON usage_records(selection_id, requested_at)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_auth ON usage_records(auth_id, auth_index)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_account_id ON usage_records(account_id, requested_at)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_failed ON usage_records(failed, status_code) WHERE failed = 1`,
}

// ensureSchema brings the database up to the layout this build expects. It is
// additive for usage records. Retired tables are removed by explicit versioned
// migrations; accumulated usage statistics survive plugin upgrades.
func (s *Storage) ensureSchema() error {
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read user_version: %w", err)
	}
	// A newer database was written by a newer plugin. Its extra columns and
	// any layout change we cannot express additively mean we must not touch it.
	if version > schemaVersion {
		return fmt.Errorf("database schema v%d is newer than this plugin supports (v%d): upgrade the plugin", version, schemaVersion)
	}

	defs := make([]string, len(tableColumns))
	for i, c := range tableColumns {
		defs[i] = c.name + " " + c.ddl
	}
	if _, err := s.db.Exec("CREATE TABLE IF NOT EXISTS usage_records (" + strings.Join(defs, ", ") + ")"); err != nil {
		return fmt.Errorf("create table: %w", err)
	}

	existing, err := s.existingColumns()
	if err != nil {
		return err
	}
	for _, c := range tableColumns {
		if existing[c.name] {
			continue
		}
		if _, err := s.db.Exec("ALTER TABLE usage_records ADD COLUMN " + c.name + " " + c.ddl); err != nil {
			return fmt.Errorf("add column %s: %w", c.name, err)
		}
	}
	for _, idx := range tableIndexes {
		if _, err := s.db.Exec(idx); err != nil {
			return fmt.Errorf("create index: %w", err)
		}
	}

	if version < 2 {
		// 作者：long。终态功能退役后只删除其独立表，SQLite 会一并移除从属索引；用量记录及其索引完整保留。
		if _, err := s.db.Exec("DROP TABLE IF EXISTS request_lifecycle"); err != nil {
			return fmt.Errorf("drop retired table: %w", err)
		}
		// 作者：long。版本未推进时始终重试回收，包括没有版本号的旧库，避免上次已删表但压缩失败后永久留下空闲页。
		if err := s.Vacuum(); err != nil {
			return fmt.Errorf("reclaim retired table space: %w", err)
		}
	}

	if version != schemaVersion {
		if _, err := s.db.Exec("PRAGMA user_version = " + fmt.Sprint(schemaVersion)); err != nil {
			return fmt.Errorf("set user_version: %w", err)
		}
	}
	return nil
}

// existingColumns lists the columns currently present on usage_records.
func (s *Storage) existingColumns() (map[string]bool, error) {
	rows, err := s.db.Query("SELECT name FROM pragma_table_info('usage_records')")
	if err != nil {
		return nil, fmt.Errorf("read table info: %w", err)
	}
	defer rows.Close()

	columns := make(map[string]bool, len(tableColumns))
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan table info: %w", err)
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate table info: %w", err)
	}
	return columns, nil
}

// InsertBatch inserts multiple usage records in a single transaction.
func (s *Storage) InsertBatch(records []model.UsageRecord) error {
	if len(records) == 0 {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`
		INSERT INTO usage_records (
			request_id, trace_id, selection_id, session_id, parent_session_id, provider, base_url,
			executor_type, model, response_model, alias, api_key, is_native_key, access_provider,
			auth_id, auth_index, account_id, auth_type, source,
			reasoning_effort, service_tier, effective_service_tier, response_service_tier,
			stream, generate, requested_at, latency_ms, ttft_ms,
			failed, status_code, error_type, failure_body, response_headers,
			input_tokens, output_tokens, reasoning_tokens,
			cached_tokens, cache_read_tokens, cache_creation_tokens, total_tokens,
			cache_creation_5m_tokens, cache_creation_1h_tokens, text_input_tokens, image_input_tokens,
			audio_input_tokens, video_input_tokens, file_input_tokens, cached_text_tokens,
			cached_image_tokens, cached_audio_tokens, text_output_tokens, image_output_tokens,
			audio_output_tokens, request_body_bytes, response_body_bytes, measurements
		) SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
		WHERE ? OR NOT EXISTS (SELECT 1 FROM usage_records WHERE request_id = ?)
	`)
	if err != nil {
		return fmt.Errorf("prepare insert: %w", err)
	}
	defer stmt.Close()

	var inserted int64
	insertedRecords := make([]model.UsageRecord, 0, len(records))
	for _, r := range records {
		reqAt := r.RequestedAt
		if reqAt.IsZero() {
			reqAt = time.Now()
		}
		failureBody := r.Failure.Body
		if len(failureBody) > maxFailureBody {
			failureBody = strings.ToValidUTF8(failureBody[:maxFailureBody], "")
		}
		// The error identifier is extracted at write time so failure grouping
		// stays a plain indexed GROUP BY instead of a JSON scan per query.
		errorType := ""
		if r.Failed {
			errorType = extractErrorType(failureBody)
		}

		result, err := stmt.Exec(
			r.RequestID,
			r.TraceID,
			r.SelectionID,
			r.SessionID,
			r.ParentSessionID,
			r.Provider,
			r.BaseURL,
			r.ExecutorType,
			r.Model,
			r.ResponseModel,
			r.Alias,
			r.APIKey,
			r.IsNativeKey,
			r.AccessProvider,
			r.AuthID,
			r.AuthIndex,
			r.AccountID,
			r.AuthType,
			r.Source,
			r.ReasoningEffort,
			r.ServiceTier,
			r.EffectiveServiceTier,
			r.ResponseServiceTier,
			r.Stream,
			r.Generate,
			// Keep the zone-less legacy representation in UTC wall time. Query
			// boundaries are converted from the Beijing calendar before binding.
			timezone.FormatStorage(reqAt),
			r.Latency.Milliseconds(),
			r.TTFT.Milliseconds(),
			r.Failed,
			normalizeHTTPStatusCode(r.Failure.StatusCode),
			errorType,
			failureBody,
			serializeFailureHeaders(r.Failed, r.ResponseHeaders),
			r.Detail.InputTokens,
			r.Detail.OutputTokens,
			r.Detail.ReasoningTokens,
			r.Detail.CachedTokens,
			r.Detail.CacheReadTokens,
			r.Detail.CacheCreationTokens,
			r.Detail.TotalTokens,
			r.Detail.CacheCreation5mTokens,
			r.Detail.CacheCreation1hTokens,
			r.Detail.TextInputTokens,
			r.Detail.ImageInputTokens,
			r.Detail.AudioInputTokens,
			r.Detail.VideoInputTokens,
			r.Detail.FileInputTokens,
			r.Detail.CachedTextTokens,
			r.Detail.CachedImageTokens,
			r.Detail.CachedAudioTokens,
			r.Detail.TextOutputTokens,
			r.Detail.ImageOutputTokens,
			r.Detail.AudioOutputTokens,
			r.RequestBodyBytes,
			r.ResponseBodyBytes,
			serializeMeasurements(r.Detail.Measurements),
			strings.TrimSpace(r.RequestID) == "",
			r.RequestID,
		)
		if err != nil {
			return fmt.Errorf("exec insert: %w", err)
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		inserted += count
		if count > 0 {
			insertedRecords = append(insertedRecords, r)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// 作者：long。只有真正提交的新用量才标脏；重放被去重的批次不能触发无用全量刷新。
	if inserted > 0 {
		s.addInsertedOptions(insertedRecords)
		s.overviewCache().changed(false)
	}
	return nil
}

func buildWhere(filter model.UsageFilter) (string, []interface{}) {
	var clauses []string
	var args []interface{}

	if filter.StartTime != nil {
		clauses = append(clauses, "requested_at >= ?")
		args = append(args, timezone.FormatStorage(*filter.StartTime))
	}
	if filter.EndTime != nil {
		clauses = append(clauses, "requested_at < ?")
		args = append(args, timezone.FormatStorage(*filter.EndTime))
	}
	if filter.Model != "" {
		clauses = append(clauses, "model = ?")
		args = append(args, filter.Model)
	}
	if filter.Provider != "" {
		// 作者：long。站源里的提供商允许输入一段名称搜索，但通配符按字面匹配，避免扩大结果范围。
		clauses = append(clauses, "provider LIKE ? ESCAPE '!'")
		args = append(args, literalContainsPattern(filter.Provider))
	}
	if filter.BaseURL != "" {
		// 作者：long。出站地址使用字面子串匹配，查询只绑定参数，不把 URL 片段当 SQL 通配符。
		clauses = append(clauses, "base_url LIKE ? ESCAPE '!'")
		args = append(args, literalContainsPattern(filter.BaseURL))
	}
	if filter.APIKey != "" {
		clauses = append(clauses, "api_key = ?")
		args = append(args, filter.APIKey)
	}
	if filter.Source != "" {
		clauses = append(clauses, "source = ?")
		args = append(args, filter.Source)
	}
	if filter.AuthID != "" {
		clauses = append(clauses, "auth_id = ?")
		args = append(args, filter.AuthID)
	}
	if filter.AccountID != "" {
		clauses = append(clauses, "account_id = ?")
		args = append(args, filter.AccountID)
	}
	if filter.Session != "" {
		clauses = append(clauses, "session_id = ?")
		args = append(args, filter.Session)
	}
	if filter.Trace != "" {
		clauses = append(clauses, "trace_id = ?")
		args = append(args, filter.Trace)
	}
	if filter.Selection != "" {
		clauses = append(clauses, "selection_id = ?")
		args = append(args, filter.Selection)
	}
	if filter.Failed != nil {
		if *filter.Failed {
			clauses = append(clauses, "failed = 1")
		} else {
			clauses = append(clauses, "failed = 0")
		}
	}
	if filter.StatusCode != nil {
		if *filter.StatusCode == 0 {
			clauses = append(clauses, "(status_code = 0 OR status_code < 100 OR status_code > 599)")
		} else {
			clauses = append(clauses, "status_code = ?")
			args = append(args, *filter.StatusCode)
		}
	}
	if filter.Keyword != "" {
		// 作者：long。搜索框表示字面子串，模型名中的下划线和输入的百分号不能扩大成SQL通配符。
		kw := literalContainsPattern(filter.Keyword)
		clauses = append(clauses, "(request_id LIKE ? ESCAPE '!' OR trace_id LIKE ? ESCAPE '!' OR selection_id LIKE ? ESCAPE '!' OR session_id LIKE ? ESCAPE '!' OR account_id LIKE ? ESCAPE '!' OR model LIKE ? ESCAPE '!' OR alias LIKE ? ESCAPE '!' OR api_key LIKE ? ESCAPE '!' OR failure_body LIKE ? ESCAPE '!')")
		args = append(args, kw, kw, kw, kw, kw, kw, kw, kw, kw)
	}

	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	return where, args
}

// 作者：long。字段筛选与关键字都按字面子串解释，防止百分号或下划线意外匹配整批记录。
func literalContainsPattern(value string) string {
	return "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(value) + "%"
}

// failureStats groups failed requests by upstream status and error type, and
// attaches one truncated sample body per group for quick triage.
func (s *Storage) failureStats(where string, args []interface{}) ([]model.FailureStat, error) {
	// The failure-only clause is ANDed onto the caller's filter.
	clause := "failed = 1"
	if where != "" {
		clause = strings.TrimPrefix(where, "WHERE ") + " AND failed = 1"
	}

	rows, err := s.db.Query(fmt.Sprintf(`
		SELECT
			status_code,
			COALESCE(error_type, ''),
			COUNT(*),
			COALESCE(MAX(CASE WHEN failure_body != '' THEN SUBSTR(failure_body, 1, 300) END), '')
		FROM usage_records
		WHERE %s
		GROUP BY status_code, error_type
		ORDER BY COUNT(*) DESC, status_code
		LIMIT 20
	`, clause), args...)
	if err != nil {
		return nil, fmt.Errorf("query failure stats: %w", err)
	}
	defer rows.Close()

	stats := []model.FailureStat{}
	for rows.Next() {
		var f model.FailureStat
		if err := rows.Scan(&f.StatusCode, &f.ErrorType, &f.Requests, &f.Sample); err != nil {
			return nil, fmt.Errorf("scan failure stats: %w", err)
		}
		stats = append(stats, f)
	}
	return stats, rows.Err()
}

// GetRecords returns paginated usage records.
func (s *Storage) GetRecords(filter model.UsageFilter) (*model.RecordListResponse, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	where, args := buildWhere(filter)

	var total int64
	if err := s.db.QueryRow("SELECT COUNT(*) FROM usage_records "+where, args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count records: %w", err)
	}

	page := max(filter.Page, 1)
	pageSize := filter.PageSize
	if pageSize <= 0 {
		pageSize = 20
	}
	pageSize = min(pageSize, 200)
	// 作者：long。超末页只返回总数与空数组，保持原分页契约并避免 OFFSET 溢出。
	if total == 0 || int64(page-1) > (total-1)/int64(pageSize) {
		return &model.RecordListResponse{Total: total, Page: page, PageSize: pageSize, Items: []model.StoredRecord{}}, nil
	}

	rows, err := s.db.Query(fmt.Sprintf(`
		SELECT
			id, request_id, COALESCE(trace_id, ''), COALESCE(selection_id, ''), COALESCE(session_id, ''), COALESCE(parent_session_id, ''),
			COALESCE(provider, ''), COALESCE(base_url, ''), COALESCE(executor_type, ''),
			COALESCE(model, ''), COALESCE(response_model, ''), COALESCE(alias, ''), COALESCE(api_key, ''),
			COALESCE(is_native_key, 0), COALESCE(access_provider, ''),
			COALESCE(auth_id, ''), COALESCE(auth_index, ''), COALESCE(account_id, ''), COALESCE(auth_type, ''), COALESCE(source, ''),
			COALESCE(reasoning_effort, ''), COALESCE(service_tier, ''), COALESCE(effective_service_tier, ''), COALESCE(response_service_tier, ''),
			stream, generate, requested_at, latency_ms, ttft_ms,
			failed, status_code, COALESCE(error_type, ''), COALESCE(failure_body, ''), COALESCE(response_headers, ''),
			input_tokens, output_tokens, reasoning_tokens,
			cached_tokens, cache_read_tokens, cache_creation_tokens, total_tokens,
			cache_creation_5m_tokens, cache_creation_1h_tokens, text_input_tokens, image_input_tokens,
			audio_input_tokens, video_input_tokens, file_input_tokens, cached_text_tokens,
			cached_image_tokens, cached_audio_tokens, text_output_tokens, image_output_tokens,
			audio_output_tokens, request_body_bytes, response_body_bytes, COALESCE(measurements, '')
		FROM usage_records
		%s
		ORDER BY id DESC
		LIMIT ? OFFSET ?
	`, where), append(args, pageSize, (page-1)*pageSize)...)
	if err != nil {
		return nil, fmt.Errorf("query records: %w", err)
	}
	defer rows.Close()

	items := make([]model.StoredRecord, 0, pageSize)
	for rows.Next() {
		var rawHeaders string
		var rawMeasurements string
		var r model.StoredRecord
		if err := rows.Scan(
			&r.ID,
			&r.RequestID,
			&r.TraceID,
			&r.SelectionID,
			&r.SessionID,
			&r.ParentSessionID,
			&r.Provider,
			&r.BaseURL,
			&r.ExecutorType,
			&r.Model,
			&r.ResponseModel,
			&r.Alias,
			&r.APIKey,
			&r.IsNativeKey,
			&r.AccessProvider,
			&r.AuthID,
			&r.AuthIndex,
			&r.AccountID,
			&r.AuthType,
			&r.Source,
			&r.ReasoningEffort,
			&r.ServiceTier,
			&r.EffectiveServiceTier,
			&r.ResponseServiceTier,
			&r.Stream,
			&r.Generate,
			&r.RequestedAt,
			&r.LatencyMs,
			&r.TTFTMs,
			&r.Failed,
			&r.StatusCode,
			&r.ErrorType,
			&r.FailureBody,
			&rawHeaders,
			&r.InputTokens,
			&r.OutputTokens,
			&r.ReasoningTokens,
			&r.CachedTokens,
			&r.CacheReadTokens,
			&r.CacheCreationTokens,
			&r.TotalTokens,
			&r.CacheCreation5mTokens,
			&r.CacheCreation1hTokens,
			&r.TextInputTokens,
			&r.ImageInputTokens,
			&r.AudioInputTokens,
			&r.VideoInputTokens,
			&r.FileInputTokens,
			&r.CachedTextTokens,
			&r.CachedImageTokens,
			&r.CachedAudioTokens,
			&r.TextOutputTokens,
			&r.ImageOutputTokens,
			&r.AudioOutputTokens,
			&r.RequestBodyBytes,
			&r.ResponseBodyBytes,
			&rawMeasurements,
		); err != nil {
			return nil, fmt.Errorf("scan record: %w", err)
		}
		if rawHeaders != "" {
			_ = json.Unmarshal([]byte(rawHeaders), &r.ResponseHeaders)
		}
		if rawMeasurements != "" {
			_ = json.Unmarshal([]byte(rawMeasurements), &r.Measurements)
		}
		items = append(items, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate records: %w", err)
	}

	return &model.RecordListResponse{
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Items:    items,
	}, nil
}

// DeleteFilter 删除当前明细查询条件命中的全部记录。分页参数不参与删除，
// 这样“清理查询结果”不会只删除当前页而留下同一条件的其它记录。作者：long
func (s *Storage) DeleteFilter(filter model.UsageFilter) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	where, args := buildWhere(filter)
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("begin delete transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.Exec("DELETE FROM usage_records "+where, args...)
	if err != nil {
		return 0, fmt.Errorf("delete records: %w", err)
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count deleted records: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit delete transaction: %w", err)
	}
	if deleted > 0 {
		s.invalidateOptions()
		// 作者：long。清理返回后不能继续展示已删除用量，也不能让正在计算的旧快照重新发布。
		s.overviewCache().changed(true)
	}
	return deleted, nil
}

// GetOptions 返回筛选下拉项快照；写入只增量补充新值，删除后才重建，避免每分钟反复扫描历史表。作者：long。
func (s *Storage) GetOptions() (*model.OptionsResponse, error) {
	// 作者：long。先取得存储读锁，让已提交写入和对应缓存更新作为一个整体对筛选页可见。
	s.mu.RLock()
	defer s.mu.RUnlock()
	s.optionsMu.RLock()
	if s.optionsCache != nil {
		response := cloneOptions(s.optionsCache)
		s.optionsMu.RUnlock()
		return response, nil
	}
	s.optionsMu.RUnlock()

	// 作者：long。缓存首次构建与并发读取串行，避免多个请求同时扫描相同的历史字段。
	s.optionsMu.Lock()
	defer s.optionsMu.Unlock()
	if s.optionsCache != nil {
		return cloneOptions(s.optionsCache), nil
	}
	response, err := s.queryOptions()
	if err != nil {
		return nil, err
	}
	s.optionsCache = response
	return cloneOptions(response), nil
}

func (s *Storage) queryOptions() (*model.OptionsResponse, error) {
	distinct := func(column string) ([]string, error) {
		rows, err := s.db.Query(fmt.Sprintf(
			"SELECT DISTINCT %s FROM usage_records WHERE %s != '' ORDER BY %s", column, column, column))
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		values := []string{}
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				return nil, err
			}
			values = append(values, v)
		}
		return values, rows.Err()
	}

	var err error
	resp := &model.OptionsResponse{}
	if resp.Models, err = distinct("model"); err != nil {
		return nil, fmt.Errorf("query model options: %w", err)
	}
	if resp.Providers, err = distinct("provider"); err != nil {
		return nil, fmt.Errorf("query provider options: %w", err)
	}
	if resp.APIKeys, err = distinct("api_key"); err != nil {
		return nil, fmt.Errorf("query api_key options: %w", err)
	}
	if resp.Auths, err = distinct("auth_id"); err != nil {
		return nil, fmt.Errorf("query auth options: %w", err)
	}
	if resp.AccountIDs, err = distinct("account_id"); err != nil {
		return nil, fmt.Errorf("query account_id options: %w", err)
	}
	rows, err := s.db.Query("SELECT DISTINCT CASE WHEN status_code BETWEEN 100 AND 599 THEN status_code ELSE 0 END FROM usage_records WHERE failed = 1 ORDER BY 1")
	if err != nil {
		return nil, fmt.Errorf("query failure status options: %w", err)
	}
	defer rows.Close()
	resp.FailureStatusCodes = []int{}
	for rows.Next() {
		var statusCode int
		if err := rows.Scan(&statusCode); err != nil {
			return nil, fmt.Errorf("scan failure status option: %w", err)
		}
		resp.FailureStatusCodes = append(resp.FailureStatusCodes, statusCode)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate failure status options: %w", err)
	}
	return resp, nil
}

func cloneOptions(source *model.OptionsResponse) *model.OptionsResponse {
	return &model.OptionsResponse{
		Models:             append([]string{}, source.Models...),
		Providers:          append([]string{}, source.Providers...),
		APIKeys:            append([]string{}, source.APIKeys...),
		Auths:              append([]string{}, source.Auths...),
		AccountIDs:         append([]string{}, source.AccountIDs...),
		FailureStatusCodes: append([]int{}, source.FailureStatusCodes...),
	}
}

func (s *Storage) addInsertedOptions(records []model.UsageRecord) {
	s.optionsMu.Lock()
	defer s.optionsMu.Unlock()
	if s.optionsCache == nil {
		return
	}
	for _, record := range records {
		s.optionsCache.Models = addSortedString(s.optionsCache.Models, record.Model)
		s.optionsCache.Providers = addSortedString(s.optionsCache.Providers, record.Provider)
		s.optionsCache.APIKeys = addSortedString(s.optionsCache.APIKeys, record.APIKey)
		s.optionsCache.Auths = addSortedString(s.optionsCache.Auths, record.AuthID)
		s.optionsCache.AccountIDs = addSortedString(s.optionsCache.AccountIDs, record.AccountID)
		if record.Failed {
			s.optionsCache.FailureStatusCodes = addSortedStatus(s.optionsCache.FailureStatusCodes, normalizeHTTPStatusCode(record.Failure.StatusCode))
		}
	}
}

func (s *Storage) invalidateOptions() {
	s.optionsMu.Lock()
	s.optionsCache = nil
	s.optionsMu.Unlock()
}

// addSortedString 在保持 SQL 排序契约的同时去重，避免新明细写入后重扫整张表。作者：long。
func addSortedString(values []string, value string) []string {
	if value == "" {
		return values
	}
	index := sort.SearchStrings(values, value)
	if index < len(values) && values[index] == value {
		return values
	}
	values = append(values, "")
	copy(values[index+1:], values[index:])
	values[index] = value
	return values
}

// addSortedStatus 维持失败状态筛选项的升序，包含 CPA 归一化后的未知状态 0。作者：long。
func addSortedStatus(values []int, value int) []int {
	index := sort.SearchInts(values, value)
	if index < len(values) && values[index] == value {
		return values
	}
	values = append(values, 0)
	copy(values[index+1:], values[index:])
	values[index] = value
	return values
}

// Stats reports file sizes, record counts and reclaimable space. File sizes
// include the WAL and shared-memory sidecars; free pages are what VACUUM can
// return to the filesystem.
func (s *Storage) Stats(retentionDays int) (*model.StorageStats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var pageCount, freePages, pageSize int64
	if err := s.db.QueryRow("PRAGMA page_count").Scan(&pageCount); err != nil {
		return nil, fmt.Errorf("read page_count: %w", err)
	}
	if err := s.db.QueryRow("PRAGMA freelist_count").Scan(&freePages); err != nil {
		return nil, fmt.Errorf("read freelist_count: %w", err)
	}
	if err := s.db.QueryRow("PRAGMA page_size").Scan(&pageSize); err != nil {
		return nil, fmt.Errorf("read page_size: %w", err)
	}

	var recordCount int64
	var oldest, newest sql.NullString
	if err := s.db.QueryRow(
		// 作者：long。独立标量子查询让 COUNT 使用计数路径，最早/最晚时间各取索引端点。
		`SELECT (SELECT COUNT(*) FROM usage_records),
		 (SELECT MIN(requested_at) FROM usage_records), (SELECT MAX(requested_at) FROM usage_records)`,
	).Scan(&recordCount, &oldest, &newest); err != nil {
		return nil, fmt.Errorf("query storage totals: %w", err)
	}

	dbSize := fileSize(s.dbPath)
	walSize := fileSize(s.dbPath + "-wal")
	shmSize := fileSize(s.dbPath + "-shm")

	return &model.StorageStats{
		DBPath:           s.dbPath,
		DBSizeBytes:      dbSize,
		WALSizeBytes:     walSize,
		SHMSizeBytes:     shmSize,
		TotalSizeBytes:   dbSize + walSize + shmSize,
		RecordCount:      recordCount,
		OldestRecordAt:   oldest.String,
		NewestRecordAt:   newest.String,
		ReclaimableBytes: freePages * pageSize,
		RetentionDays:    retentionDays,
	}, nil
}

// Vacuum rebuilds the database file and truncates the WAL, releasing pages
// left behind by deleted records. It blocks writes for the duration.
func (s *Storage) Vacuum() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.truncateWAL(); err != nil {
		return fmt.Errorf("checkpoint before vacuum: %w", err)
	}
	if _, err := s.db.Exec("VACUUM"); err != nil {
		return fmt.Errorf("vacuum: %w", err)
	}
	if err := s.truncateWAL(); err != nil {
		return fmt.Errorf("checkpoint after vacuum: %w", err)
	}
	return nil
}

func (s *Storage) truncateWAL() error {
	var busy, pages, checkpointed int
	if err := s.db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &pages, &checkpointed); err != nil {
		return err
	}
	// 作者：long。SQLite 会把其他读者阻塞的截断作为结果行返回，不能只看 SQL 执行错误就宣告回收成功。
	if busy != 0 {
		return fmt.Errorf("WAL checkpoint busy: %d/%d pages checkpointed", checkpointed, pages)
	}
	return nil
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

// CleanRetention applies the configured retention window to usage records.
func (s *Storage) CleanRetention(retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		return 0, nil
	}
	cutoff := time.Now().In(timezone.BusinessLocation).AddDate(0, 0, -retentionDays)
	return s.DeleteRange(nil, &cutoff)
}

// DeleteRange 按北京时间换算后的半开区间清理用量，双空边界表示全部记录。作者：long。
func (s *Storage) DeleteRange(start, end *time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	clauses, args := []string{}, []any{}
	if start != nil {
		clauses = append(clauses, "requested_at >= ?")
		args = append(args, timezone.FormatStorage(*start))
	}
	if end != nil {
		clauses = append(clauses, "requested_at < ?")
		args = append(args, timezone.FormatStorage(*end))
	}
	query := "DELETE FROM usage_records"
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	// 作者：long。显式事务保留失败时的原子性，触发器以 FAIL 中止语句也不能留下半次删除或过期缓存。
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	result, err := tx.Exec(query, args...)
	if err != nil {
		return 0, fmt.Errorf("delete usage records: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	// 作者：long。删除提交后立即失效，即使后续 VACUUM 失败，也不能继续显示已删除记录。
	if count > 0 {
		s.invalidateOptions()
		s.overviewCache().changed(true)
	}
	return count, nil
}

// serializeMeasurements 只保存名称和值有效的计量项，避免空标签或非有限数污染 API JSON。作者：long。
func serializeMeasurements(items *[]model.UsageMeasurement) sql.NullString {
	if items == nil || len(*items) == 0 {
		return sql.NullString{}
	}
	clean := make([]model.UsageMeasurement, 0, len(*items))
	for _, item := range *items {
		name := strings.TrimSpace(item.Name)
		if name == "" || item.Value == nil {
			continue
		}
		value := *item.Value
		if math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		clean = append(clean, model.UsageMeasurement{
			Name:  name,
			Value: &value,
			Unit:  strings.TrimSpace(item.Unit),
		})
	}
	if len(clean) == 0 {
		return sql.NullString{}
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return sql.NullString{}
	}
	return sql.NullString{String: string(raw), Valid: true}
}
