package plugin

import (
	"encoding/json"
	"strings"
	"time"

	"cpa-usage-stats/internal/model"
)

const (
	// 作者：long。usage 可能先于响应到达，暂留执行关联用于补齐；超时及容量上限防止未完成调用无限占用内存。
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
	updatedAt         time.Time
}

type requestInterceptAfterRequest struct {
	RequestID string `json:"RequestID"`
	Body      []byte `json:"Body"`
}

type responseInterceptRequest struct {
	Kind      string `json:"Kind"`
	RequestID string `json:"RequestID"`
	Stream    bool   `json:"Stream"`
	Body      []byte `json:"Body"`
}

type streamChunkInterceptRequest struct {
	RequestID  string `json:"RequestID"`
	ChunkIndex int    `json:"ChunkIndex"`
	Body       []byte `json:"Body"`
}

type requestInterceptResponse struct{}
type responseInterceptResponse struct{}
type streamChunkInterceptResponse struct{}

func (p *Instance) handleRequestInterceptAfter(payload []byte) ([]byte, error) {
	var req requestInterceptAfterRequest
	if json.Unmarshal(payload, &req) == nil && strings.TrimSpace(req.RequestID) != "" {
		p.captureRequestBody(req.RequestID, int64(len(req.Body)))
	}
	return okEnvelope(requestInterceptResponse{})
}

func (p *Instance) handleResponseIntercept(payload []byte) ([]byte, error) {
	var req responseInterceptRequest
	if json.Unmarshal(payload, &req) == nil && req.Kind == "execution" && !req.Stream {
		p.captureResponseBody(req.RequestID, int64(len(req.Body)))
	}
	return okEnvelope(responseInterceptResponse{})
}

func (p *Instance) handleStreamChunkIntercept(payload []byte) ([]byte, error) {
	var req streamChunkInterceptRequest
	if json.Unmarshal(payload, &req) == nil {
		p.captureStreamChunk(req.RequestID, req.ChunkIndex, int64(len(req.Body)))
	}
	return okEnvelope(streamChunkInterceptResponse{})
}

func (p *Instance) captureRequestBody(requestID string, size int64) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return
	}
	now := time.Now()
	p.mu.RLock()
	defer p.mu.RUnlock()
	p.transferCaptureMu.Lock()
	defer p.transferCaptureMu.Unlock()
	p.maybePruneTransferCaptures(now)
	capture := p.getTransferCapture(requestID, now)
	capture.requestBodyBytes = size
	capture.requestKnown = true
	capture.updatedAt = now
	p.transferCaptures[requestID] = capture
	p.queueTransferUpdate(requestID, capture)
}

func (p *Instance) captureResponseBody(requestID string, size int64) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return
	}
	now := time.Now()
	p.mu.RLock()
	defer p.mu.RUnlock()
	p.transferCaptureMu.Lock()
	defer p.transferCaptureMu.Unlock()
	p.maybePruneTransferCaptures(now)
	capture := p.getTransferCapture(requestID, now)
	capture.responseBodyBytes = size
	capture.responseKnown = true
	capture.updatedAt = now
	p.transferCaptures[requestID] = capture
	p.queueTransferUpdate(requestID, capture)
}

func (p *Instance) captureStreamChunk(requestID string, chunkIndex int, size int64) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" || chunkIndex < 0 {
		return
	}
	now := time.Now()
	p.mu.RLock()
	defer p.mu.RUnlock()
	p.transferCaptureMu.Lock()
	defer p.transferCaptureMu.Unlock()
	p.maybePruneTransferCaptures(now)
	capture := p.getTransferCapture(requestID, now)
	// 作者：long。CPA 对每个流式响应按递增索引调用钩子；重复索引不重复累计，header-init 的 -1 已在入口忽略。
	if chunkIndex > capture.lastChunkIndex {
		capture.responseBodyBytes += size
		capture.responseKnown = true
		capture.lastChunkIndex = chunkIndex
	}
	capture.updatedAt = now
	p.transferCaptures[requestID] = capture
	p.queueTransferUpdate(requestID, capture)
}

func (p *Instance) queueTransferUpdate(requestID string, capture transferCapture) {
	// 作者：long。usage 异步投递可能早于最后响应块，后台合并累计值，避免在流式热路径同步写 SQLite。
	if capture.usageSeen && p.worker != nil {
		p.worker.UpdateTransfer(requestID, model.BodyTransfer{
			RequestBodyBytes:  cloneInt64(capture.requestBodyBytes, capture.requestKnown),
			ResponseBodyBytes: cloneInt64(capture.responseBodyBytes, capture.responseKnown),
		})
	}
}

func (p *Instance) getTransferCapture(requestID string, now time.Time) transferCapture {
	if p.transferCaptures == nil {
		p.transferCaptures = make(map[string]transferCapture)
	}
	if capture, ok := p.transferCaptures[requestID]; ok {
		return capture
	}
	if len(p.transferCaptures) >= maxTransferCaptures {
		p.evictOldestTransferCapture()
	}
	return transferCapture{lastChunkIndex: -1, updatedAt: now}
}

func (p *Instance) maybePruneTransferCaptures(now time.Time) {
	p.transferChecks++
	if p.transferChecks%transferPruneCheckInterval != 0 {
		return
	}
	for requestID, capture := range p.transferCaptures {
		if now.Sub(capture.updatedAt) > transferCaptureTTL {
			delete(p.transferCaptures, requestID)
		}
	}
}

func (p *Instance) evictOldestTransferCapture() {
	var oldestID string
	var oldest time.Time
	for requestID, capture := range p.transferCaptures {
		if oldestID == "" || capture.updatedAt.Before(oldest) {
			oldestID = requestID
			oldest = capture.updatedAt
		}
	}
	if oldestID != "" {
		delete(p.transferCaptures, oldestID)
	}
}

func cloneInt64(value int64, known bool) *int64 {
	if !known {
		return nil
	}
	copy := value
	return &copy
}
