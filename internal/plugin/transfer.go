package plugin

import (
	"encoding/json"
	"strings"
	"time"

	"cpa-usage-stats/internal/model"
)

const (
	// 作者：long。usage 与拦截钩子的 RequestID 由 CPA 分别生成；TraceID 加模型才是两条事件流的共同关联线索。
	transferCaptureTTL         = 30 * time.Minute
	maxTransferCaptures        = 8192
	transferPruneCheckInterval = 128
)

type transferCapture struct {
	requestBodyBytes  int64
	responseBodyBytes int64
	lastChunkIndex    int
	requestKnown      bool
	responseKnown     bool
	usageSeen         bool
	usageRequestID    string
	traceID           string
	model             string
	requestedModel    string
	updatedAt         time.Time
}

type transferTraceKey struct {
	captureKey string
	ambiguous  bool
	updatedAt  time.Time
}

type transferRequestKey struct {
	captureKey string
	updatedAt  time.Time
}

type requestInterceptAfterRequest struct {
	RequestID      string `json:"RequestID"`
	TraceID        string `json:"TraceID"`
	Model          string `json:"Model"`
	RequestedModel string `json:"RequestedModel"`
	Body           []byte `json:"Body"`
}

type responseInterceptRequest struct {
	Kind      string `json:"Kind"`
	RequestID string `json:"RequestID"`
	Model     string `json:"Model"`
	Stream    bool   `json:"Stream"`
	Body      []byte `json:"Body"`
}

type streamChunkInterceptRequest struct {
	RequestID  string `json:"RequestID"`
	Model      string `json:"Model"`
	ChunkIndex int    `json:"ChunkIndex"`
	Body       []byte `json:"Body"`
}

type requestInterceptResponse struct{}
type responseInterceptResponse struct{}
type streamChunkInterceptResponse struct{}

func (p *Instance) handleRequestInterceptAfter(payload []byte) ([]byte, error) {
	var req requestInterceptAfterRequest
	if json.Unmarshal(payload, &req) == nil && strings.TrimSpace(req.RequestID) != "" {
		p.captureRequestBody(req.RequestID, req.TraceID, req.Model, req.RequestedModel, int64(len(req.Body)))
	}
	return okEnvelope(requestInterceptResponse{})
}

func (p *Instance) handleResponseIntercept(payload []byte) ([]byte, error) {
	var req responseInterceptRequest
	if json.Unmarshal(payload, &req) == nil && req.Kind == "execution" && !req.Stream {
		p.captureResponseBody(req.RequestID, req.Model, int64(len(req.Body)))
	}
	return okEnvelope(responseInterceptResponse{})
}

func (p *Instance) handleStreamChunkIntercept(payload []byte) ([]byte, error) {
	var req streamChunkInterceptRequest
	if json.Unmarshal(payload, &req) == nil {
		p.captureStreamChunk(req.RequestID, req.Model, req.ChunkIndex, int64(len(req.Body)))
	}
	return okEnvelope(streamChunkInterceptResponse{})
}

func (p *Instance) captureRequestBody(requestID, traceID, modelName, requestedModel string, size int64) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return
	}
	now := time.Now()
	p.mu.RLock()
	defer p.mu.RUnlock()
	p.transferCaptureMu.Lock()
	defer p.transferCaptureMu.Unlock()
	p.ensureTransferIndexes()
	p.maybePruneTransferCaptures(now)
	key := p.resolveCaptureKey(requestID, traceID, modelName, now)
	capture := p.getTransferCapture(key, now)
	capture.requestBodyBytes = size
	capture.requestKnown = true
	capture.traceID = strings.TrimSpace(traceID)
	capture.model = strings.TrimSpace(modelName)
	capture.requestedModel = strings.TrimSpace(requestedModel)
	capture.updatedAt = now
	p.transferCaptures[key] = capture
	p.indexTransferCapture(key, requestID, capture, now)
	p.queueTransferUpdate(capture)
}

func (p *Instance) captureResponseBody(requestID, modelName string, size int64) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return
	}
	now := time.Now()
	p.mu.RLock()
	defer p.mu.RUnlock()
	p.transferCaptureMu.Lock()
	defer p.transferCaptureMu.Unlock()
	p.ensureTransferIndexes()
	p.maybePruneTransferCaptures(now)
	key := p.captureKeyForRequest(requestID, modelName, now)
	capture := p.getTransferCapture(key, now)
	capture.responseBodyBytes = size
	capture.responseKnown = true
	capture.updatedAt = now
	p.transferCaptures[key] = capture
	p.indexTransferCapture(key, requestID, capture, now)
	p.queueTransferUpdate(capture)
}

func (p *Instance) captureStreamChunk(requestID, modelName string, chunkIndex int, size int64) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" || chunkIndex < 0 {
		return
	}
	now := time.Now()
	p.mu.RLock()
	defer p.mu.RUnlock()
	p.transferCaptureMu.Lock()
	defer p.transferCaptureMu.Unlock()
	p.ensureTransferIndexes()
	p.maybePruneTransferCaptures(now)
	key := p.captureKeyForRequest(requestID, modelName, now)
	capture := p.getTransferCapture(key, now)
	// 作者：long。CPA 按递增索引调用流式钩子；重复索引不重复累计，header-init 的 -1 已在入口忽略。
	if chunkIndex > capture.lastChunkIndex {
		capture.responseBodyBytes += size
		capture.responseKnown = true
		capture.lastChunkIndex = chunkIndex
	}
	capture.updatedAt = now
	p.transferCaptures[key] = capture
	p.indexTransferCapture(key, requestID, capture, now)
	p.queueTransferUpdate(capture)
}

func (p *Instance) captureKeyForRequest(requestID, modelName string, now time.Time) string {
	if key, ok := p.transferByRequest[requestID]; ok {
		key.updatedAt = now
		p.transferByRequest[requestID] = key
		if _, exists := p.transferCaptures[key.captureKey]; exists {
			return key.captureKey
		}
	}
	return p.resolveCaptureKey(requestID, "", modelName, now)
}

func (p *Instance) resolveUsageCaptureKey(record model.UsageRecord) string {
	requestID := strings.TrimSpace(record.RequestID)
	if mapping, ok := p.transferByRequest[requestID]; ok {
		mapping.updatedAt = time.Now()
		p.transferByRequest[requestID] = mapping
		if _, exists := p.transferCaptures[mapping.captureKey]; exists {
			return mapping.captureKey
		}
	}
	traceID := strings.TrimSpace(record.TraceID)
	modelNames := []string{strings.TrimSpace(record.Model), strings.TrimSpace(record.Alias)}
	if traceID != "" {
		for _, modelName := range modelNames {
			if modelName == "" {
				continue
			}
			index := traceModelIndex(traceID, modelName)
			if entry, ok := p.transferByTrace[index]; ok {
				entry.updatedAt = time.Now()
				p.transferByTrace[index] = entry
				if !entry.ambiguous {
					return entry.captureKey
				}
			}
		}
	}
	return p.resolveCaptureKey(record.RequestID, traceID, record.Model, time.Now())
}

func (p *Instance) resolveCaptureKey(requestID, traceID, modelName string, now time.Time) string {
	traceID = strings.TrimSpace(traceID)
	modelName = strings.TrimSpace(modelName)
	if traceID == "" || modelName == "" {
		return "request:" + strings.TrimSpace(requestID)
	}
	index := traceModelIndex(traceID, modelName)
	if entry, ok := p.transferByTrace[index]; ok {
		entry.updatedAt = now
		p.transferByTrace[index] = entry
		if !entry.ambiguous {
			return entry.captureKey
		}
		return "request:" + strings.TrimSpace(requestID)
	}
	key := "trace:" + index
	p.transferByTrace[index] = transferTraceKey{captureKey: key, updatedAt: now}
	return key
}

func traceModelIndex(traceID, modelName string) string {
	return strings.TrimSpace(traceID) + "\x00" + strings.TrimSpace(modelName)
}

func (p *Instance) indexTransferCapture(key, requestID string, capture transferCapture, now time.Time) {
	if capture.traceID != "" {
		for _, modelName := range []string{capture.model, capture.requestedModel} {
			if modelName == "" {
				continue
			}
			index := traceModelIndex(capture.traceID, modelName)
			entry, exists := p.transferByTrace[index]
			if !exists {
				p.transferByTrace[index] = transferTraceKey{captureKey: key, updatedAt: now}
			} else if entry.captureKey != key {
				entry.captureKey = ""
				entry.ambiguous = true
				entry.updatedAt = now
				p.transferByTrace[index] = entry
			}
		}
	}
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return
	}
	if _, exists := p.transferByRequest[requestID]; !exists && len(p.transferByRequest) >= maxTransferCaptures {
		p.evictOldestTransferRequestKey()
	}
	p.transferByRequest[requestID] = transferRequestKey{captureKey: key, updatedAt: now}
}

func (p *Instance) indexUsageCapture(key string, record model.UsageRecord) {
	capture := p.transferCaptures[key]
	p.indexTransferCapture(key, record.RequestID, capture, capture.updatedAt)
}

func (p *Instance) queueTransferUpdate(capture transferCapture) {
	// 作者：long。usage 插件记录与拦截钩子的 RequestID 不同；补写必须使用 usage 行自身的 ID。
	if capture.usageSeen && capture.usageRequestID != "" && p.worker != nil {
		p.worker.UpdateTransfer(capture.usageRequestID, model.BodyTransfer{
			RequestBodyBytes:  cloneInt64(capture.requestBodyBytes, capture.requestKnown),
			ResponseBodyBytes: cloneInt64(capture.responseBodyBytes, capture.responseKnown),
		})
	}
}

func (p *Instance) getTransferCapture(key string, now time.Time) transferCapture {
	p.ensureTransferIndexes()
	if capture, ok := p.transferCaptures[key]; ok {
		return capture
	}
	if len(p.transferCaptures) >= maxTransferCaptures {
		p.evictOldestTransferCapture()
	}
	return transferCapture{lastChunkIndex: -1, updatedAt: now}
}

func (p *Instance) ensureTransferIndexes() {
	if p.transferCaptures == nil {
		p.transferCaptures = make(map[string]transferCapture)
	}
	if p.transferByTrace == nil {
		p.transferByTrace = make(map[string]transferTraceKey)
	}
	if p.transferByRequest == nil {
		p.transferByRequest = make(map[string]transferRequestKey)
	}
}

func (p *Instance) maybePruneTransferCaptures(now time.Time) {
	p.transferChecks++
	if p.transferChecks%transferPruneCheckInterval != 0 {
		return
	}
	for key, capture := range p.transferCaptures {
		if now.Sub(capture.updatedAt) > transferCaptureTTL {
			delete(p.transferCaptures, key)
		}
	}
	for index, entry := range p.transferByTrace {
		if entry.ambiguous {
			if now.Sub(entry.updatedAt) > transferCaptureTTL {
				delete(p.transferByTrace, index)
			}
			continue
		}
		_, captureExists := p.transferCaptures[entry.captureKey]
		if !captureExists || now.Sub(entry.updatedAt) > transferCaptureTTL {
			delete(p.transferByTrace, index)
		}
	}
	for requestID, entry := range p.transferByRequest {
		_, captureExists := p.transferCaptures[entry.captureKey]
		if !captureExists || now.Sub(entry.updatedAt) > transferCaptureTTL {
			delete(p.transferByRequest, requestID)
		}
	}
}

func (p *Instance) evictOldestTransferCapture() {
	var oldestKey string
	var oldest time.Time
	for key, capture := range p.transferCaptures {
		if oldestKey == "" || capture.updatedAt.Before(oldest) {
			oldestKey = key
			oldest = capture.updatedAt
		}
	}
	if oldestKey == "" {
		return
	}
	delete(p.transferCaptures, oldestKey)
	for index, entry := range p.transferByTrace {
		if entry.captureKey == oldestKey {
			delete(p.transferByTrace, index)
		}
	}
	for requestID, entry := range p.transferByRequest {
		if entry.captureKey == oldestKey {
			delete(p.transferByRequest, requestID)
		}
	}
}

func (p *Instance) evictOldestTransferRequestKey() {
	var oldestID string
	var oldest time.Time
	for requestID, entry := range p.transferByRequest {
		if oldestID == "" || entry.updatedAt.Before(oldest) {
			oldestID = requestID
			oldest = entry.updatedAt
		}
	}
	if oldestID != "" {
		delete(p.transferByRequest, oldestID)
	}
}

func cloneInt64(value int64, known bool) *int64 {
	if !known {
		return nil
	}
	copy := value
	return &copy
}
