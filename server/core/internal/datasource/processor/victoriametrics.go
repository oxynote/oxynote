package processor

import (
	"fmt"
	"math"
	"strings"
	"unicode"

	"github.com/oxynote/oxynote/server/core/internal/variable"
)

// VictoriaMetrics represents a VictoriaMetrics data source processor. It
// serves the Prometheus HTTP API and runs MetricsQL.
type VictoriaMetrics struct {
	prometheusAPI
}

// NewVictoriaMetrics creates a new VictoriaMetrics data source processor.
func NewVictoriaMetrics(inp Input) *VictoriaMetrics {
	return &VictoriaMetrics{prometheusAPI{inp: inp}}
}

// MetricsQLStrings returns the parts of q, a MetricsQL query, that a value
// is escaped for. They are those of PromQL, but a metric name takes escapes
// and no quotes. The matchers of a quoted name can hold an or, whose other
// side the name would not apply to.
func MetricsQLStrings(q string) []variable.String {
	return promQLStrings(q, func(name, brace string) (string, bool) {
		name, ok := escapeMetricsQLName(name)

		return name + brace, ok
	})
}

// escapeMetricsQLName returns name with an escape for every character that
// cannot stand in a MetricsQL name. Most are written as their code. A code
// has four digits at most, so a character above them takes a backslash. It
// reports false when the character is not printable, as a backslash cannot
// escape that.
func escapeMetricsQLName(name string) (string, bool) {
	var b strings.Builder

	for i, r := range name {
		switch {
		case r == '_' || unicode.IsLetter(r) || (i > 0 && r >= '0' && r <= '9'):
			b.WriteRune(r)
		case r <= math.MaxUint16:
			fmt.Fprintf(&b, `\u%04x`, r)
		case !unicode.IsPrint(r):
			return "", false
		default:
			b.WriteByte('\\')
			b.WriteRune(r)
		}
	}

	return b.String(), true
}
