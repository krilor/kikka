package tui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/krilor/kikka/internal/chat"
)

func (m *model) sessionUsage() chat.Usage {
	usage := m.usage
	for _, worker := range m.minions.sessions {
		usage.Add(worker.tokenUsage())
	}
	return usage
}

func formatUsage(usage chat.Usage) string {
	var percent float64
	if usage.InputTokens > 0 {
		percent = 100 * float64(usage.InputTokensDetails.CachedTokens) / float64(usage.InputTokens)
	}
	label := fmt.Sprintf("%s(%.0f%%)/%s", compactTokens(usage.InputTokens), percent, compactTokens(usage.OutputTokens))
	if usage.CostReported {
		if usage.CostCents > 0 && usage.CostCents < 0.01 {
			return label + " · <0.01¢"
		}
		return fmt.Sprintf("%s · %.2f¢", label, usage.CostCents)
	}
	return label
}

func compactTokens(tokens int) string {
	for _, unit := range []struct {
		size   int
		suffix string
	}{{1_000_000_000, "G"}, {1_000_000, "M"}, {1_000, "k"}} {
		if tokens >= unit.size {
			value := strconv.FormatFloat(float64(tokens)/float64(unit.size), 'f', 2, 64)
			return strings.TrimRight(strings.TrimRight(value, "0"), ".") + unit.suffix
		}
	}
	return strconv.Itoa(tokens)
}

func usageLabel(usage chat.Usage) string {
	if usage == (chat.Usage{}) {
		return ""
	}
	return dim.Render("  " + formatUsage(usage))
}
