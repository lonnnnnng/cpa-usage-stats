package storage

import (
	"fmt"

	"cpa-usage-stats/internal/model"
)

// UpdateBodyTransfers 幂等补齐先入库、后完成响应的调用，返回尚未写入的请求。作者：long。
func (s *Storage) UpdateBodyTransfers(updates map[string]model.BodyTransfer) (map[string]model.BodyTransfer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`
		UPDATE usage_records SET
			request_body_bytes = COALESCE(?, request_body_bytes),
			response_body_bytes = CASE
				WHEN ? IS NULL THEN response_body_bytes
				ELSE MAX(COALESCE(response_body_bytes, 0), ?) END
		WHERE request_id = ?
	`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	missing := make(map[string]model.BodyTransfer)
	var affected int64
	for requestID, transfer := range updates {
		result, err := stmt.Exec(transfer.RequestBodyBytes, transfer.ResponseBodyBytes, transfer.ResponseBodyBytes, requestID)
		if err != nil {
			return nil, fmt.Errorf("update body transfer: %w", err)
		}
		count, err := result.RowsAffected()
		if err != nil {
			return nil, err
		}
		affected += count
		if count == 0 {
			missing[requestID] = transfer
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if affected > 0 {
		s.overviewCache().changed(false)
	}
	return missing, nil
}
