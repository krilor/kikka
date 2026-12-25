package tui

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/krilor/kikka/internal/chat"
)

type priceRange struct {
	min float64
	max float64
	ok  bool
}

func modelCostValues(cost *chat.ModelCost) [4]string {
	if cost == nil {
		return [4]string{"—", "—", "—", "—"}
	}
	return [4]string{
		modelCostPrice(cost.Input),
		modelCostPrice(cost.Output),
		modelCostPrice(cost.CacheWrite),
		modelCostPrice(cost.CacheRead),
	}
}

func parsePrice(value string) (float64, bool) {
	s := strings.TrimSpace(value)
	s = strings.TrimPrefix(s, "$")
	s = strings.ReplaceAll(s, ",", "")
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false
	}
	return v, true
}

func (m *model) modelCostRanges() [4]priceRange {
	var ranges [4]priceRange
	for _, mo := range m.models {
		if mo.Cost == nil {
			continue
		}
		for i, raw := range modelCostValues(mo.Cost) {
			v, ok := parsePrice(raw)
			if !ok {
				continue
			}
			if !ranges[i].ok {
				ranges[i] = priceRange{min: v, max: v, ok: true}
				continue
			}
			ranges[i].min = min(ranges[i].min, v)
			ranges[i].max = max(ranges[i].max, v)
		}
	}
	return ranges
}

func pricePosition(v float64, r priceRange) float64 {
	if !r.ok || r.max <= r.min {
		return 0
	}
	var t float64
	if r.min > 0 && v > 0 {
		t = (math.Log(v) - math.Log(r.min)) / (math.Log(r.max) - math.Log(r.min))
	} else {
		t = (v - r.min) / (r.max - r.min)
	}
	return max(0, min(1, t))
}

func priceColorHex(t float64) string {
	t = max(0, min(1, t))
	type rgb struct{ r, g, b float64 }
	green := rgb{80, 200, 120}
	yellow := rgb{235, 205, 80}
	red := rgb{230, 85, 85}
	var from, to rgb
	var u float64
	if t <= 0.5 {
		from, to, u = green, yellow, t*2
	} else {
		from, to, u = yellow, red, (t-0.5)*2
	}
	r := int(math.Round(from.r + (to.r-from.r)*u))
	g := int(math.Round(from.g + (to.g-from.g)*u))
	b := int(math.Round(from.b + (to.b-from.b)*u))
	return fmt.Sprintf("#%02x%02x%02x", r, g, b)
}

func renderModelCostCell(value string, width int, r priceRange, selectable bool) string {
	padded := fmt.Sprintf("%*s", width, value)
	if !selectable {
		return dim.Render(padded)
	}
	v, ok := parsePrice(value)
	if !ok || !r.ok {
		return dim.Render(padded)
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(priceColorHex(pricePosition(v, r)))).Render(padded)
}
