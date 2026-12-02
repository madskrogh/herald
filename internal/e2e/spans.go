package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// SendSpan sends one span to the stack's Collector over OTLP/HTTP, encoded
// as JSON.
func (s *Stack) SendSpan(ctx context.Context, span Span) error {
	attrs := make([]otlpKeyValue, 0, len(span.Attributes))
	for k, v := range span.Attributes {
		attrs = append(attrs, otlpString(k, v))
	}
	start, end := span.Start, span.End
	if start.IsZero() {
		start = time.Now()
		end = start.Add(time.Millisecond)
	}
	links := make([]otlpLink, len(span.Links))
	for i, l := range span.Links {
		links[i] = otlpLink(l)
	}
	req := otlpRequest{ResourceSpans: []otlpResourceSpans{{
		Resource: otlpResource{Attributes: []otlpKeyValue{otlpString("service.name", span.ServiceName)}},
		ScopeSpans: []otlpScopeSpans{{
			Scope: otlpScope{Name: "github.com/madskrogh/herald/internal/e2e"},
			Spans: []otlpSpan{{
				TraceID:           span.TraceID,
				SpanID:            span.SpanID,
				ParentSpanID:      span.ParentSpanID,
				Name:              span.Name,
				Kind:              otlpSpanKindInternal,
				StartTimeUnixNano: strconv.FormatInt(start.UnixNano(), 10),
				EndTimeUnixNano:   strconv.FormatInt(end.UnixNano(), 10),
				Attributes:        attrs,
				Links:             links,
				Status:            otlpStatus{Code: otlpStatusCodes[span.StatusCode]},
			}},
		}},
	}}}
	body, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("send span: encode: %w", err)
	}
	header := http.Header{"Content-Type": {"application/json"}}
	data, err := s.post(ctx, s.otlpURL+"/v1/traces", header, body)
	if err != nil {
		return fmt.Errorf("send span: %w", err)
	}
	// The Collector answers 200 OK even when it rejects the span, and says
	// so in the response.
	var resp struct {
		PartialSuccess struct {
			RejectedSpans string `json:"rejectedSpans"`
			ErrorMessage  string `json:"errorMessage"`
		} `json:"partialSuccess"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return fmt.Errorf("send span: decode response: %w", err)
	}
	if p := resp.PartialSuccess; p.RejectedSpans != "" && p.RejectedSpans != "0" {
		return fmt.Errorf("send span: Collector rejected it: %s", p.ErrorMessage)
	}
	return nil
}

// WaitSpans waits until ClickHouse holds at least one span of the trace with
// the given ID, and returns the trace's spans stored so far, ordered by span
// ID. The Collector batches spans before it exports them, so they arrive a
// moment after they are sent, and the spans of a larger trace may arrive in
// more than one batch.
func (s *Stack) WaitSpans(ctx context.Context, traceID string) ([]Span, error) {
	spans, err := s.waitSpans(ctx, spansQuery, "trace_id", traceID, 1)
	if err != nil {
		return nil, fmt.Errorf("trace %s: waiting for its spans: %w", traceID, err)
	}
	return spans, nil
}

// WaitMessageTrace waits until ClickHouse holds at least n spans of the
// trace the Message with the given ID was handed off in, and returns them,
// ordered by span ID. Spans that arrive later aren't returned.
func (s *Stack) WaitMessageTrace(ctx context.Context, messageID string, n int) ([]Span, error) {
	spans, err := s.waitSpans(ctx, messageTraceQuery, "message_id", messageID, n)
	if err != nil {
		return spans, fmt.Errorf("message %s: waiting for %d spans of its trace, have %d: %w", messageID, n, len(spans), err)
	}
	return spans, nil
}

// WaitBatchesLinkedTo waits until ClickHouse holds at least one span that
// links to the span with the given ID, and returns those stored so far,
// ordered by span ID.
func (s *Stack) WaitBatchesLinkedTo(ctx context.Context, spanID string) ([]Span, error) {
	spans, err := s.waitSpans(ctx, linkedSpansQuery, "span_id", spanID, 1)
	if err != nil {
		return nil, fmt.Errorf("span %s: waiting for spans linked to it: %w", spanID, err)
	}
	return spans, nil
}

// WaitRunSpans waits until RunSpans returns at least n spans, and returns
// them.
func (s *Stack) WaitRunSpans(ctx context.Context, tenantID string, n int) ([]Span, error) {
	spans, err := s.waitSpans(ctx, runSpansQuery, "tenant_id", tenantID, n)
	if err != nil {
		return spans, fmt.Errorf("tenant %s: waiting for %d spans of its run, have %d: %w", tenantID, n, len(spans), err)
	}
	return spans, nil
}

// waitSpans runs query, with the query parameter param set to value, until
// it returns at least n spans, and returns the last spans it returned.
func (s *Stack) waitSpans(ctx context.Context, query, param, value string, n int) ([]Span, error) {
	var spans []Span
	err := poll(ctx, func() (bool, error) {
		var err error
		spans, err = s.querySpans(ctx, query, param, value)
		return len(spans) >= n, err
	})
	return spans, err
}

// The OTLP/JSON encoding of an export request, as much of it as SendSpan
// uses. IDs are hex and timestamps decimal strings, as OTLP/JSON requires.
type (
	otlpRequest struct {
		ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
	}
	otlpResourceSpans struct {
		Resource   otlpResource     `json:"resource"`
		ScopeSpans []otlpScopeSpans `json:"scopeSpans"`
	}
	otlpResource struct {
		Attributes []otlpKeyValue `json:"attributes"`
	}
	otlpScopeSpans struct {
		Scope otlpScope  `json:"scope"`
		Spans []otlpSpan `json:"spans"`
	}
	otlpScope struct {
		Name string `json:"name"`
	}
	otlpSpan struct {
		TraceID           string         `json:"traceId"`
		SpanID            string         `json:"spanId"`
		ParentSpanID      string         `json:"parentSpanId,omitempty"`
		Name              string         `json:"name"`
		Kind              int            `json:"kind"`
		StartTimeUnixNano string         `json:"startTimeUnixNano"`
		EndTimeUnixNano   string         `json:"endTimeUnixNano"`
		Attributes        []otlpKeyValue `json:"attributes"`
		Links             []otlpLink     `json:"links,omitempty"`
		Status            otlpStatus     `json:"status"`
	}
	otlpLink struct {
		TraceID string `json:"traceId"`
		SpanID  string `json:"spanId"`
	}
	otlpStatus struct {
		Code int `json:"code"`
	}
	otlpKeyValue struct {
		Key   string    `json:"key"`
		Value otlpValue `json:"value"`
	}
	otlpValue struct {
		StringValue string `json:"stringValue"`
	}
)

// otlpSpanKindInternal is SPAN_KIND_INTERNAL.
const otlpSpanKindInternal = 1

// otlpStatusCodes maps a span's status, as ClickHouse stores it, to its
// OTLP status code. Unset is 0, OTLP's default.
var otlpStatusCodes = map[string]int{"Unset": 0, "Ok": 1, "Error": 2}

func otlpString(key, value string) otlpKeyValue {
	return otlpKeyValue{Key: key, Value: otlpValue{StringValue: value}}
}
