package e2e

// The spans the checks read: loading the check queries (*.sql) and running
// them in ClickHouse. The end-to-end tests' own waits on these queries are
// in spans.go.

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Span is one span, as sent to the Collector and as read back from
// ClickHouse.
type Span struct {
	// TraceID, SpanID and ParentSpanID are in hex, as OTLP/JSON and
	// ClickHouse write them.
	TraceID string
	SpanID  string
	// ParentSpanID is empty for a root span.
	ParentSpanID string
	Name         string
	ServiceName  string
	// Start and End are when the span started and ended. SendSpan sends a
	// span that starts now and lasts a millisecond if Start is zero.
	Start, End time.Time
	// StatusCode is the span's status: Unset, Ok or Error.
	StatusCode string
	Attributes map[string]string
	// Links are the spans the span links to.
	Links []Link
	// ResourceAttributes are those of the service that sent the span,
	// service.name among them. SendSpan sends only service.name, from
	// ServiceName.
	ResourceAttributes map[string]string
}

// Link is a span's link to another span, in hex.
type Link struct {
	TraceID, SpanID string
}

// Queries for spans in ClickHouse, each selecting the same columns, which
// querySpans reads, ordered by span ID.
var (
	// spansQuery selects one trace's spans. It takes the query parameter
	// trace_id.
	//
	//go:embed spans.sql
	spansQuery string
	// messageTraceQuery selects the spans of the trace a Message was handed
	// off in. It takes the query parameter message_id.
	//
	//go:embed message_trace.sql
	messageTraceQuery string
	// linkedSpansQuery selects the spans that link to a span. It takes the
	// query parameter span_id.
	//
	//go:embed linked_spans.sql
	linkedSpansQuery string
	// runSpansQuery selects the spans of a Tenant's run. It takes the query
	// parameter tenant_id.
	//
	//go:embed run_spans.sql
	runSpansQuery string
)

// RunSpans returns the spans of the run of the Tenant with the given ID:
// every span of each trace that has a span of the Tenant's, and the Batches
// that link to the Tenant's handoffs. Spans that haven't reached ClickHouse
// yet aren't returned.
func (s *Stack) RunSpans(ctx context.Context, tenantID string) ([]Span, error) {
	return s.querySpans(ctx, runSpansQuery, "tenant_id", tenantID)
}

// querySpans runs query in ClickHouse, with the query parameter param set to
// value, and returns the spans it selects.
func (s *Stack) querySpans(ctx context.Context, query, param, value string) ([]Span, error) {
	// wait_end_of_query makes ClickHouse report an error that happens while
	// it streams rows as an error status, not as text after the rows.
	params := url.Values{"param_" + param: {value}, "wait_end_of_query": {"1"}}
	target := s.clickHouseURL + "/?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(query))
	if err != nil {
		return nil, fmt.Errorf("query spans by %s %s: %w", param, value, err)
	}
	req.Header.Set("Content-Type", "text/plain")
	data, err := send(req)
	if err != nil {
		return nil, fmt.Errorf("query spans by %s %s: %w", param, value, err)
	}
	var spans []Span
	dec := json.NewDecoder(bytes.NewReader(data))
	for dec.More() {
		var row struct {
			TraceID      string `json:"TraceId"`
			SpanID       string `json:"SpanId"`
			ParentSpanID string `json:"ParentSpanId"`
			SpanName     string `json:"SpanName"`
			ServiceName  string `json:"ServiceName"`
			// StartNs and EndNs are Unix times in nanoseconds, as text:
			// ClickHouse quotes 64-bit integers in JSON.
			StartNs            string            `json:"StartNs"`
			EndNs              string            `json:"EndNs"`
			StatusCode         string            `json:"StatusCode"`
			SpanAttributes     map[string]string `json:"SpanAttributes"`
			ResourceAttributes map[string]string `json:"ResourceAttributes"`
			LinkTraceIDs       []string          `json:"LinkTraceIds"`
			LinkSpanIDs        []string          `json:"LinkSpanIds"`
		}
		if err := dec.Decode(&row); err != nil {
			return nil, fmt.Errorf("query spans by %s %s: decode row: %w", param, value, err)
		}
		start, err := strconv.ParseInt(row.StartNs, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("query spans by %s %s: span %s: start %q: %w", param, value, row.SpanID, row.StartNs, err)
		}
		end, err := strconv.ParseInt(row.EndNs, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("query spans by %s %s: span %s: end %q: %w", param, value, row.SpanID, row.EndNs, err)
		}
		if len(row.LinkTraceIDs) != len(row.LinkSpanIDs) {
			return nil, fmt.Errorf("query spans by %s %s: span %s: %d link trace IDs and %d span IDs", param, value, row.SpanID, len(row.LinkTraceIDs), len(row.LinkSpanIDs))
		}
		var links []Link
		for i, id := range row.LinkSpanIDs {
			links = append(links, Link{TraceID: row.LinkTraceIDs[i], SpanID: id})
		}
		spans = append(spans, Span{
			TraceID:            row.TraceID,
			SpanID:             row.SpanID,
			ParentSpanID:       row.ParentSpanID,
			Name:               row.SpanName,
			ServiceName:        row.ServiceName,
			Start:              time.Unix(0, start).UTC(),
			End:                time.Unix(0, end).UTC(),
			StatusCode:         row.StatusCode,
			Attributes:         row.SpanAttributes,
			Links:              links,
			ResourceAttributes: row.ResourceAttributes,
		})
	}
	return spans, nil
}
