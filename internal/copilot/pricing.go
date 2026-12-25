package copilot

import (
	_ "embed"
	"fmt"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"

	"github.com/krilor/kikka/internal/chat"
)

//go:embed models-and-pricing.yml
var modelPricingYAML []byte

type pricingEntry struct {
	Model       string `yaml:"model"`
	Threshold   string `yaml:"threshold"`
	Tier        string `yaml:"tier"`
	Input       string `yaml:"input"`
	CachedInput string `yaml:"cached_input"`
	Output      string `yaml:"output"`
	CacheWrite  string `yaml:"cache_write"`
}

var pricingCatalog struct {
	once    sync.Once
	byModel map[string][]pricingEntry
	err     error
}

func pricesForModel(modelID string) (*chat.ModelCost, error) {
	pricingCatalog.once.Do(func() {
		var entries []pricingEntry
		if err := yaml.Unmarshal(modelPricingYAML, &entries); err != nil {
			pricingCatalog.err = fmt.Errorf("parse embedded model pricing: %w", err)
			return
		}
		pricingCatalog.byModel = make(map[string][]pricingEntry, len(entries))
		for _, entry := range entries {
			key := normalizeModelName(entry.Model)
			pricingCatalog.byModel[key] = append(pricingCatalog.byModel[key], entry)
		}
	})
	if pricingCatalog.err != nil {
		return nil, pricingCatalog.err
	}

	entries := pricingCatalog.byModel[normalizeModelName(modelID)]
	if len(entries) == 0 {
		return nil, nil
	}
	// Use the Default tier when the pricing file lists context-length tiers.
	entry := entries[0]
	for _, candidate := range entries {
		if strings.EqualFold(candidate.Tier, "Default") {
			entry = candidate
			break
		}
	}
	cost := &chat.ModelCost{
		Input: entry.Input, Output: entry.Output,
		CacheRead: entry.CachedInput, CacheWrite: entry.CacheWrite,
	}
	if cost.Input == "" && cost.Output == "" && cost.CacheRead == "" && cost.CacheWrite == "" {
		return nil, nil
	}
	return cost, nil
}

func normalizeModelName(name string) string {
	if i := strings.IndexByte(name, '['); i >= 0 {
		name = name[:i]
	}
	var normalized strings.Builder
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			normalized.WriteRune(r)
		}
	}
	return normalized.String()
}
