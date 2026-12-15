package processor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oxynote/oxynote/server/core/internal/datasource/credentials"
	"github.com/oxynote/oxynote/server/core/internal/variable"
	"github.com/prometheus/client_golang/api"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
)

var (
	// _promQLNamePattern matches a metric or function name that stands
	// without quotes.
	_promQLNamePattern = regexp.MustCompile(`^[A-Za-z_:][A-Za-z0-9_:]*$`)

	// _promQLDottedNamePattern matches a name that is a metric's even where a
	// number is expected, such as the http.requests of OpenTelemetry.
	_promQLDottedNamePattern = regexp.MustCompile(`^[A-Za-z_:][A-Za-z0-9_:.]*$`)

	// _promQLLabelPattern matches a label name that stands without quotes.
	_promQLLabelPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

	// _promQLMatchOperatorPattern matches a text that ends with the operator
	// of a label matcher.
	_promQLMatchOperatorPattern = regexp.MustCompile(`(?:=|=~|!=|!~)$`)

	// _promQLOperatorPattern matches a text that ends with an operator that
	// takes a number.
	_promQLOperatorPattern = regexp.MustCompile(`(?i)(?:[+\-*/%^<>=@]|\b(?:offset|bool|atan2))$`)

	// _promQLLabelFunctionPattern matches a text that ends with a function
	// whose arguments are strings, except the first.
	_promQLLabelFunctionPattern = regexp.MustCompile(
		`(?i)\blabel_(?:copy|del|join|keep|lowercase|map|match|mismatch|move|replace|set|transform|uppercase|value)\s*$`,
	)

	// _promQLCountValuesPattern matches a text that ends with the function
	// whose first argument is a string.
	_promQLCountValuesPattern = regexp.MustCompile(`(?i)\bcount_values\s*(?:(?:by|without)\s*\([^)]*\)\s*)?$`)

	// _promQLGroupingPattern matches a text that a list of label names in
	// parentheses follows.
	_promQLGroupingPattern = regexp.MustCompile(`(?i)\b(?:by|without|on|ignoring|group_left|group_right)\s*$`)
)

const (
	// _queryLimit defines the maximum number of data points to return in a query.
	_queryLimit = 1000

	// _metadataLimit defines the maximum number of metadata entries to return.
	_metadataLimit = 1000

	// _labelLimit defines the maximum number of labels to return.
	_labelLimit = 100

	// _labelValuesLimit defines the maximum number of label values to return.
	_labelValuesLimit = 10000
)

// prometheusAPI sends the calls of a data source that serves the
// Prometheus HTTP API. It authenticates with the data source's credentials.
type prometheusAPI struct {
	inp       Input
	transport ownTransport
}

// Close closes the idle connections of the data source's own transport.
// Without a CA certificate its connections belong to the transport every
// client shares.
func (pa *prometheusAPI) Close() error {
	pa.transport.close()

	return nil
}

// TestConnection tests the connection to the data source.
func (pa *prometheusAPI) TestConnection(ctx context.Context) (ConnectionStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	client, err := pa.client()
	if err != nil {
		if errors.Is(err, credentials.ErrInvalidCACertificate) {
			return ConnectionStatusInvalidCACertificate, nil
		}

		return "", fmt.Errorf("error creating prometheus client: %w", err)
	}

	res, err := client.Buildinfo(ctx)
	if err != nil {
		if perr, ok := errors.AsType[*v1.Error](err); ok && perr.Type == v1.ErrClient &&
			(perr.Msg == "client error: 401" || perr.Msg == "client error: 403") {
			return ConnectionStatusUnauthorized, nil
		}

		return ConnectionStatusUnreachable, nil
	}

	// TODO: Add a supported list of versions.
	if res.Version == "" {
		return ConnectionStatusVersionNotSupported, nil
	}

	return ConnectionStatusSuccess, nil
}

// Metadata retrieves the metadata of the data source. A server may keep
// none, as VictoriaMetrics does unless its writer sends it, so without any
// it lists the metric names, with no type or help.
func (pa *prometheusAPI) Metadata(ctx context.Context) (*PrometheusMetadataResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	client, err := pa.client()
	if err != nil {
		return nil, fmt.Errorf("error creating prometheus client: %w", err)
	}

	md, err := client.Metadata(ctx, "", strconv.Itoa(_metadataLimit))
	if err != nil {
		return nil, prometheusAPIError(err, "error fetching metadata")
	}

	if len(md) > 0 {
		return &PrometheusMetadataResult{Result: md}, nil
	}

	names, _, _, err := client.LabelValues(ctx, model.MetricNameLabel, nil, time.Time{}, time.Time{}, v1.WithLimit(_metadataLimit))
	if err != nil {
		return nil, prometheusAPIError(err, "error fetching metric names")
	}

	md = make(map[string][]v1.Metadata, len(names))

	for _, n := range names {
		md[string(n)] = []v1.Metadata{}
	}

	return &PrometheusMetadataResult{Result: md}, nil
}

// QueryRange performs a query against the Prometheus data source.
func (pa *prometheusAPI) QueryRange(ctx context.Context, q string, tr TimeRange) (*PrometheusQueryResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	client, err := pa.client()
	if err != nil {
		return nil, fmt.Errorf("error creating prometheus client: %w", err)
	}

	ntr := tr.Normalize()

	v, warns, _, err := client.QueryRange(ctx, ntr.ProcessPrometheusQuery(q), v1.Range{
		Start: ntr.From,
		End:   ntr.To,
		Step:  ntr.QueryStep(),
	}, v1.WithLimit(_queryLimit))
	if err != nil {
		return nil, prometheusAPIError(err, "error performing query")
	}

	// VictoriaMetrics ignores the limit, so the series are cut here the way
	// Prometheus cuts them.
	if m, ok := v.(model.Matrix); ok && len(m) > _queryLimit {
		v = m[:_queryLimit]

		warns = append(warns, "results truncated due to limit")
	}

	return &PrometheusQueryResult{
		Type:     v.Type(),
		Result:   v,
		Warnings: warns,
	}, nil
}

// LabelNames retrieves all label names from the Prometheus data source.
// The matchers parameter can be used to filter label names by series selectors.
func (pa *prometheusAPI) LabelNames(ctx context.Context, matchers []string, tr TimeRange) (*PrometheusLabelNamesResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	client, err := pa.client()
	if err != nil {
		return nil, fmt.Errorf("error creating prometheus client: %w", err)
	}

	ntr := tr.Normalize()

	names, warns, _, err := client.LabelNames(
		ctx,
		matchers,
		ntr.From,
		ntr.To,
		v1.WithLimit(_labelLimit),
	)
	if err != nil {
		return nil, prometheusAPIError(err, "error fetching label names")
	}

	result := make([]string, len(names))
	for i, n := range names {
		result[i] = string(n)
	}

	return &PrometheusLabelNamesResult{
		Warnings: warns,
		Result:   result,
	}, nil
}

// LabelValues retrieves all values for a specific label from the Prometheus data source.
// The matchers parameter specifies label values by series selectors.
func (pa *prometheusAPI) LabelValues(ctx context.Context, label string, matchers []string, tr TimeRange) (*PrometheusLabelValuesResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	client, err := pa.client()
	if err != nil {
		return nil, fmt.Errorf("error creating prometheus client: %w", err)
	}

	ntr := tr.Normalize()

	// VictoriaMetrics returns an arbitrary subset when a limit applies.
	// Request one value past the cap to detect truncation, then sort
	// before cutting so a complete answer comes back in a stable order.
	values, warns, _, err := client.LabelValues(
		ctx,
		label,
		matchers,
		ntr.From,
		ntr.To,
		v1.WithLimit(_labelValuesLimit+1),
	)
	if err != nil {
		return nil, prometheusAPIError(err, "error fetching label values")
	}

	result := make([]string, len(values))
	for i, v := range values {
		result[i] = string(v)
	}

	slices.Sort(result)

	truncated := len(result) > _labelValuesLimit
	if truncated {
		result = result[:_labelValuesLimit]
	}

	return &PrometheusLabelValuesResult{
		Warnings:  warns,
		Result:    result,
		Truncated: truncated,
	}, nil
}

// Series retrieves series from the Prometheus data source matching the given selectors.
// The matchers parameter specifies series selectors to filter the results.
func (pa *prometheusAPI) Series(ctx context.Context, matchers []string, tr TimeRange) (*PrometheusSeriesResult, error) {
	ctx, cancel := context.WithTimeout(ctx, _queryTimeout)
	defer cancel()

	client, err := pa.client()
	if err != nil {
		return nil, fmt.Errorf("error creating prometheus client: %w", err)
	}

	ntr := tr.Normalize()

	series, warns, _, err := client.Series(
		ctx,
		matchers,
		ntr.From,
		ntr.To,
		v1.WithLimit(_labelLimit),
	)
	if err != nil {
		return nil, prometheusAPIError(err, "error fetching series")
	}

	return &PrometheusSeriesResult{
		Warnings: warns,
		Result:   series,
	}, nil
}

// client creates a Prometheus API client for the data source's URL and
// credentials.
func (pa *prometheusAPI) client() (v1.API, error) {
	rawCreds := pa.inp.Credentials()

	auth, err := rawCreds.Read()
	if err != nil {
		return nil, err
	}

	address := pa.inp.URL()

	roundTripper, err := pa.transport.roundTripper(api.DefaultRoundTripper, address, auth)
	if err != nil {
		return nil, err
	}

	if auth != nil {
		roundTripper = auth.Authorize(roundTripper, "")
	}

	client, err := api.NewClient(api.Config{
		Address:      address,
		RoundTripper: roundTripper,
	})
	if err != nil {
		return nil, fmt.Errorf("error creating prometheus client: %w", err)
	}

	return v1.NewAPI(client), nil
}

// PrometheusMetadataResult represents the result of a metadata query.
type PrometheusMetadataResult struct {
	// Result contains the query result data.
	Result any `json:"result,omitempty"`
}

// PrometheusQueryResult represents the result of a data source query.
type PrometheusQueryResult struct {
	// Warnings contains any warnings generated during the query.
	Warnings []string `json:"warnings,omitempty"`

	// Type indicates the type of the query result.
	Type model.ValueType `json:"type"`

	// Result contains the query result data.
	Result any `json:"result,omitempty"`
}

// UnmarshalJSON decodes the result into the model type a range query
// answers with, a matrix, so a result that went through JSON reads like the
// one QueryRange returned. Any other result is kept as it decodes.
func (pqr *PrometheusQueryResult) UnmarshalJSON(data []byte) error {
	var raw struct {
		Warnings []string        `json:"warnings"`
		Type     model.ValueType `json:"type"`
		Result   json.RawMessage `json:"result"`
	}

	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("decoding prometheus query result: %w", err)
	}

	*pqr = PrometheusQueryResult{
		Warnings: raw.Warnings,
		Type:     raw.Type,
	}

	if len(raw.Result) == 0 {
		return nil
	}

	if raw.Type == model.ValMatrix {
		var matrix model.Matrix

		if err := json.Unmarshal(raw.Result, &matrix); err != nil {
			return fmt.Errorf("decoding prometheus matrix: %w", err)
		}

		pqr.Result = matrix

		return nil
	}

	// NOCOV: raw.Result was cut out of a document that decoded, so it
	// decodes on its own as well.
	if err := json.Unmarshal(raw.Result, &pqr.Result); err != nil {
		return fmt.Errorf("decoding prometheus query result: %w", err)
	}

	return nil
}

// HasData reports whether the result holds any series.
func (pqr *PrometheusQueryResult) HasData() bool {
	if pqr == nil {
		return false
	}

	matrix, ok := pqr.Result.(model.Matrix)

	return ok && len(matrix) > 0
}

// Transform transforms a PrometheusQueryResult into a unified QueryResult
// based on the requested chart type.
func (pqr *PrometheusQueryResult) Transform(ct ChartType) *QueryResult {
	if ct == "" {
		return &QueryResult{Status: QueryStatusTypeNotSelected}
	}

	switch pqr.Type {
	case model.ValString:
		return &QueryResult{Status: QueryStatusChartAndDataMismatch}
	case model.ValScalar:
		return pqr.transformScalar(ct)
	case model.ValVector:
		return pqr.transformVector()
	case model.ValMatrix:
		return pqr.transformMatrix(ct)
	default:
		return &QueryResult{Status: QueryStatusNoData}
	}
}

// transformScalar transforms a scalar Prometheus result.
func (pqr *PrometheusQueryResult) transformScalar(ct ChartType) *QueryResult {
	if ct == ChartTypeLine {
		return &QueryResult{Status: QueryStatusChartAndDataMismatch}
	}

	rawJSON, err := json.Marshal(pqr.Result)
	if err != nil {
		return &QueryResult{Status: QueryStatusInvalid}
	}

	var scalar model.Scalar
	if err := json.Unmarshal(rawJSON, &scalar); err != nil {
		return &QueryResult{Status: QueryStatusInvalid}
	}

	v := float64(scalar.Value)
	if !isValidValue(v) {
		return &QueryResult{Status: QueryStatusInvalid}
	}

	return &QueryResult{
		Status: QueryStatusOK,
		Data: []QueryResultSeries{
			{
				Labels: map[string]string{},
				Metrics: [][2]any{
					{
						scalar.Timestamp.Unix(),
						v,
					},
				},
			},
		},
	}
}

// transformVector transforms a vector Prometheus result.
func (pqr *PrometheusQueryResult) transformVector() *QueryResult {
	rawJSON, err := json.Marshal(pqr.Result)
	if err != nil {
		return &QueryResult{Status: QueryStatusInvalid}
	}

	var vector model.Vector
	if err := json.Unmarshal(rawJSON, &vector); err != nil {
		return &QueryResult{Status: QueryStatusInvalid}
	}

	if len(vector) == 0 {
		return &QueryResult{Status: QueryStatusNoData}
	}

	// Check if all samples are histograms.
	allHistograms := true

	for _, sample := range vector {
		if sample.Histogram == nil {
			allHistograms = false
			break
		}
	}

	if allHistograms {
		return &QueryResult{Status: QueryStatusChartAndDataMismatch}
	}

	var (
		series        []QueryResultSeries
		hasValidValue bool
	)

	for _, sample := range vector {
		if sample.Histogram != nil {
			continue
		}

		v := float64(sample.Value)
		if !isValidValue(v) {
			continue
		}

		hasValidValue = true

		series = append(series, QueryResultSeries{
			Labels: promConvertPromMetricToLabels(sample.Metric),
			Metrics: [][2]any{
				{
					sample.Timestamp.Unix(),
					v,
				},
			},
		})
	}

	if !hasValidValue {
		return &QueryResult{Status: QueryStatusInvalid}
	}

	return &QueryResult{
		Status: QueryStatusOK,
		Data:   series,
	}
}

// transformMatrix transforms a matrix Prometheus result.
func (pqr *PrometheusQueryResult) transformMatrix(ct ChartType) *QueryResult {
	rawJSON, err := json.Marshal(pqr.Result)
	if err != nil {
		return &QueryResult{Status: QueryStatusInvalid}
	}

	var matrix model.Matrix
	if err := json.Unmarshal(rawJSON, &matrix); err != nil {
		return &QueryResult{Status: QueryStatusInvalid}
	}

	if len(matrix) == 0 {
		return &QueryResult{Status: QueryStatusNoData}
	}

	// Check if all streams are histogram-only.
	allHistograms := true

	for _, stream := range matrix {
		if len(stream.Values) > 0 {
			allHistograms = false
			break
		}
	}

	if allHistograms {
		return &QueryResult{Status: QueryStatusChartAndDataMismatch}
	}

	var (
		series        []QueryResultSeries
		hasValidValue bool
	)

	for _, stream := range matrix {
		if len(stream.Values) == 0 {
			continue
		}

		var metrics [][2]any

		if ct == ChartTypeGauge {
			// For gauge, only keep the last valid value.
			for _, sp := range slices.Backward(stream.Values) {
				v := float64(sp.Value)
				if isValidValue(v) {
					hasValidValue = true
					metrics = [][2]any{
						{
							sp.Timestamp.Unix(),
							v,
						},
					}

					break
				}
			}
		} else {
			for _, sp := range stream.Values {
				v := float64(sp.Value)
				if !isValidValue(v) {
					continue
				}

				hasValidValue = true

				metrics = append(metrics, [2]any{
					sp.Timestamp.Unix(),
					v,
				})
			}
		}

		if len(metrics) > 0 {
			series = append(series, QueryResultSeries{
				Labels:  promConvertPromMetricToLabels(stream.Metric),
				Metrics: metrics,
			})
		}
	}

	if !hasValidValue {
		return &QueryResult{Status: QueryStatusInvalid}
	}

	return &QueryResult{
		Status: QueryStatusOK,
		Data:   series,
	}
}

// PrometheusLabelNamesResult represents the result of a label names query.
type PrometheusLabelNamesResult struct {
	// Warnings contains any warnings generated during the query.
	Warnings []string `json:"warnings,omitempty"`

	// Result contains the label names.
	Result []string `json:"result,omitempty"`
}

// PrometheusLabelValuesResult represents the result of a label values query.
type PrometheusLabelValuesResult struct {
	// Warnings contains any warnings generated during the query.
	Warnings []string `json:"warnings,omitempty"`

	// Result contains the label values.
	Result []string `json:"result,omitempty"`

	// Truncated indicates the data source holds more values than Result.
	Truncated bool `json:"truncated,omitempty"`
}

// PrometheusSeriesResult represents the result of a series query.
type PrometheusSeriesResult struct {
	// Warnings contains any warnings generated during the query.
	Warnings []string `json:"warnings,omitempty"`

	// Result contains the matching series label sets.
	Result []model.LabelSet `json:"result,omitempty"`
}

// prometheusAPIError returns the error a Prometheus client error stands
// for: an outage, a refused login, a rate limit or an invalid query. Any
// other error is wrapped with msg.
func prometheusAPIError(err error, msg string) error {
	perr, ok := errors.AsType[*v1.Error](err)
	if !ok {
		return fmt.Errorf("%s: %w", msg, err)
	}

	switch {
	case perr.Type == v1.ErrServer:
		return ConnectionStatusUnreachable.Error()
	case perr.Type == v1.ErrClient && (perr.Msg == "client error: 401" || perr.Msg == "client error: 403"):
		return ConnectionStatusUnauthorized.Error()
	case perr.Type == v1.ErrClient && perr.Msg == "client error: 429":
		return ErrRateLimited
	}

	return NewInvalidQueryError(perr.Msg)
}

// promConvertPromMetricToLabels converts a Prometheus Metric (which is a set of label
// key-value pairs) into a map[string]string for easier use in our QueryResultSeries.
func promConvertPromMetricToLabels(m model.Metric) map[string]string {
	res := make(map[string]string, len(m))

	for k, v := range m {
		res[string(k)] = string(v)
	}

	return res
}

// PromQLStrings returns the parts of q, a PromQL query, that a value is
// escaped for. A string is in double quotes, single quotes or backticks.
// Outside of them a metric name that PromQL cannot read as it is becomes a
// matcher, and a label name goes into quotes, which Prometheus reads since
// version 3.
func PromQLStrings(q string) []variable.String {
	return promQLStrings(q, func(name, brace string) (string, bool) {
		if brace == "" {
			return "{__name__=" + strconv.Quote(name) + "}", true
		}

		return "{__name__=" + strconv.Quote(name) + ",", true
	})
}

// promQLStrings returns the parts of query, a PromQL or MetricsQL query, that a
// value is escaped for. metric writes a metric name that cannot stand as it
// is. brace is the text up to the opening brace of the name's matchers,
// which the result replaces, or empty when it has none.
func promQLStrings(query string, metric func(name, brace string) (string, bool)) []variable.String {
	return variable.EscapedStrings(query, `"'`, func(q string, at, open int) variable.String {
		from, to := tokenBounds(q, at, ":.")
		before, after := strings.TrimSpace(q[:from]), strings.TrimSpace(q[to:])

		part := variable.String{
			From:  from,
			To:    to,
			Whole: true,
		}

		within := byte(0)
		if open >= 0 {
			within = q[open]
		}

		switch {
		case within == '[':
			part.Escape = func(v string) (string, bool) {
				return v, isRangeValue(v)
			}
			part.Needs = "a duration such as 5m"
		case within == '{' && _promQLMatchOperatorPattern.MatchString(before):
			part.Escape = quoteValue
		case within == '{' && !strings.HasPrefix(after, "=") && !strings.HasPrefix(after, "!"):
			// a name without an operator is the metric's.
			part.Escape = func(v string) (string, bool) {
				return "__name__=" + strconv.Quote(v), v != ""
			}
			part.Needs = "a metric name"
		case within == '{', within == '(' && _promQLGroupingPattern.MatchString(q[:open]):
			part.Escape = func(v string) (string, bool) {
				return escapePromQLLabel(v, within == '(')
			}
			part.Needs = "one label name"
		case within == '(' && isPromQLTextArgument(q[:open], before):
			part.Escape = quoteValue
		case strings.HasPrefix(after, "("):
			part.Escape = func(v string) (string, bool) {
				return v, _promQLNamePattern.MatchString(v)
			}
			part.Needs = "a function name"
		default:
			brace := ""
			if strings.HasPrefix(after, "{") {
				brace = query[to : to+strings.IndexByte(q[to:], '{')+1]
				part.To += len(brace)
			}

			operand := brace == "" && !strings.HasPrefix(after, "[") && _promQLOperatorPattern.MatchString(before)

			part.Escape = func(v string) (string, bool) {
				name := strings.TrimSuffix(v, brace)

				switch {
				case strings.HasPrefix(name, "-") && strings.HasPrefix(after, "^"):
					// the power goes before the minus without parentheses.
					return "(" + name + ")", isBareValue(name, "")
				case _promQLNamePattern.MatchString(name), isNumberValue(name), strings.EqualFold(name, "-inf"):
					return v, true
				case name == "", operand && !_promQLDottedNamePattern.MatchString(name):
					return "", false
				default:
					return metric(name, brace)
				}
			}
			part.Needs = "a number or a metric name"
		}

		return part
	})
}

// isPromQLTextArgument returns true if a function takes a string where the
// text before ends. call is the part of it up to the opening parenthesis.
func isPromQLTextArgument(call, before string) bool {
	if strings.HasSuffix(before, ",") {
		return _promQLLabelFunctionPattern.MatchString(call)
	}

	return strings.HasSuffix(before, "(") && _promQLCountValuesPattern.MatchString(call)
}

// quoteValue returns v as a string in double quotes. It never fails.
func quoteValue(v string) (string, bool) {
	return strconv.Quote(v), true
}

// escapePromQLLabel returns v written as a label name, in quotes when it
// cannot stand without them. It returns false for a list of names, which
// would name no label, and for an empty name unless empty allows it.
func escapePromQLLabel(v string, empty bool) (string, bool) {
	switch {
	case v == "":
		return "", empty
	case strings.Contains(v, ","):
		return "", false
	case _promQLLabelPattern.MatchString(v):
		return v, true
	default:
		return quoteValue(v)
	}
}
