package processor

import (
	"strings"
	"testing"
	"time"

	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_ParseTraceID(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		ID     string
		Result TraceID
		Err    error
	}{
		"Empty":                  {Err: ErrInvalidTraceID},
		"Not hex":                {ID: "$trace_id", Err: ErrInvalidTraceID},
		"Path in place of an ID": {ID: "../../status", Err: ErrInvalidTraceID},
		"Line break at the end":  {ID: "ab\n", Err: ErrInvalidTraceID},
		"More than 32 digits":    {ID: strings.Repeat("a", 33), Err: ErrInvalidTraceID},
		"Full ID":                {ID: "0af7651916cd43dd8448eb211c80319c", Result: "0af7651916cd43dd8448eb211c80319c"},
		"Upper case":             {ID: "0AF7651916CD43DD8448EB211C80319C", Result: "0af7651916cd43dd8448eb211c80319c"},
		"Without leading zeros":  {ID: "ab12cd34ef5678", Result: "000000000000000000ab12cd34ef5678"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := ParseTraceID(c.ID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func FuzzParseTraceID(f *testing.F) {
	f.Add("0AF7651916CD43DD8448EB211C80319C")
	f.Add("ab\n")

	f.Fuzz(func(t *testing.T, s string) {
		id, err := ParseTraceID(s)
		if err != nil {
			require.Equal(t, ErrInvalidTraceID, err)
			require.Empty(t, id)

			return
		}

		// the ID goes into a URL as it is.
		require.Regexp(t, `^[0-9a-f]{32}\z`, string(id))
		require.True(t, strings.HasSuffix(string(id), strings.ToLower(s)), id)
	})
}

func Test_NewTrace(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 12, 21, 12, 0, 0, 5, time.UTC)
	epoch := time.Duration(at.UnixNano())

	cc := map[string]struct {
		Spans  []Span
		Start  time.Time
		Result []Span
	}{
		"No spans": {
			Spans:  []Span{},
			Start:  time.Unix(0, 0).UTC(),
			Result: []Span{},
		},
		"Spans out of order": {
			Spans: []Span{
				{ID: "c", Offset: epoch + 20},
				{ID: "b", Offset: epoch + 20, Events: []SpanEvent{
					{Name: "late", Offset: epoch + 30},
					{Name: "early", Offset: epoch - 1},
				}},
				{ID: "a", Offset: epoch, Duration: -7},
			},
			Start: at,
			Result: []Span{
				{ID: "a", Duration: -7},
				{ID: "b", Offset: 20, Events: []SpanEvent{
					{Name: "early", Offset: -1},
					{Name: "late", Offset: 30},
				}},
				{ID: "c", Offset: 20},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			resources := []TraceResource{{Service: "api"}}

			assert.Equal(t, &Trace{
				ID:        "ab",
				Start:     c.Start,
				Partial:   true,
				Resources: resources,
				Spans:     c.Result,
			}, NewTrace("ab", true, resources, c.Spans))
		})
	}
}

func Test_Trace_HasData(t *testing.T) {
	t.Parallel()

	assert.False(t, (*Trace)(nil).HasData())
	assert.False(t, (&Trace{}).HasData())
	assert.True(t, (&Trace{Spans: []Span{{}}}).HasData())
}

func Test_NewTracesResult(t *testing.T) {
	t.Parallel()

	assert.Equal(t, &TracesResult{Traces: []TraceSummary{}}, NewTracesResult([]TraceSummary{}))
	assert.Equal(t, &TracesResult{Traces: make([]TraceSummary, 100)}, NewTracesResult(make([]TraceSummary, 100)))
	assert.Equal(t, &TracesResult{Traces: make([]TraceSummary, 100), HasMore: true}, NewTracesResult(make([]TraceSummary, 101)))
}

func Test_TracesResult_HasData(t *testing.T) {
	t.Parallel()

	assert.False(t, (*TracesResult)(nil).HasData())
	assert.False(t, (&TracesResult{}).HasData())
	assert.True(t, (&TracesResult{Traces: []TraceSummary{{}}}).HasData())
}
