package copilot

import "github.com/krilor/kikka/internal/chat"

type copilotUsage struct {
	TokenDetails []struct {
		BatchSize    int64 `json:"batch_size"`
		CostPerBatch int64 `json:"cost_per_batch"` // Nanocents per batch.
		TokenCount   int64 `json:"token_count"`
	} `json:"token_details"`
}

func (u copilotUsage) applyCost(usage *chat.Usage) {
	const nanocentsPerCent = 1_000_000_000
	for _, detail := range u.TokenDetails {
		if detail.BatchSize <= 0 {
			continue
		}
		usage.CostCents += float64(detail.TokenCount) * float64(detail.CostPerBatch) / float64(detail.BatchSize) / nanocentsPerCent
		usage.CostReported = true
	}
}
