package e2e

// The reads the scenario's checks rest on, besides its spans (queries.go):
// the Tenant API's lists of Messages, Deliveries and Attempts, and the
// services' goroutine profiles. They make their requests with code of their own, here,
// not with the end-to-end helpers' request code, so that a change to a
// helper can't change what a check sees.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
	"uuid"
)

// readClient makes the checks' requests. It shares http.DefaultTransport
// with the Stack's client, so CloseIdleConnections closes its connections
// too.
var readClient = &http.Client{Timeout: 30 * time.Second}

// StatusError is the error for a response with any status but 200 OK.
type StatusError struct {
	Code int
	Body []byte
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%d %s: %s", e.Code, http.StatusText(e.Code), e.Body)
}

// send sends req and returns the response body, or a *StatusError for any
// status but 200 OK.
func send(req *http.Request) ([]byte, error) {
	res, err := readClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, &StatusError{Code: res.StatusCode, Body: data}
	}
	return data, nil
}

// get GETs path from the Tenant API with the Tenant's API key and the query
// parameters in query, if any, and decodes the response into resp. Its
// errors name the path and the query.
func (t *Tenant) get(ctx context.Context, path string, query url.Values, resp any) error {
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.stack.apiURL+path, nil)
	if err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	req.Header.Set("Authorization", "Bearer "+t.apiKey)
	data, err := send(req)
	if err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	if err := json.Unmarshal(data, resp); err != nil {
		return fmt.Errorf("GET %s: decode response: %w", path, err)
	}
	return nil
}

// Message is what the Tenant API's list Messages call gives of a Message:
// its ID, and its status, outbox, handed_off or parked (R-121).
type Message struct {
	ID     string
	Status string
}

// ListMessages lists the Messages of an Application, in the order the Tenant
// API returns them (R-123), asking for pageSize at a time and following
// next_page_token to the last page (R-24). A pageSize of 0 lets Herald
// choose (R-25). It fails if a page's next_page_token is the token that
// asked for it.
func (t *Tenant) ListMessages(ctx context.Context, applicationID string, pageSize int) ([]Message, error) {
	path := "/v1/applications/" + applicationID + "/messages"
	var messages []Message
	err := t.eachPage(path, func(query url.Values) (string, error) {
		if pageSize != 0 {
			query.Set("page_size", strconv.Itoa(pageSize))
		}
		var resp struct {
			Messages []struct {
				ID     string `json:"id"`
				Status string `json:"status"`
			} `json:"messages"`
			NextPageToken string `json:"next_page_token"`
		}
		if err := t.get(ctx, path, query, &resp); err != nil {
			return "", err
		}
		for _, m := range resp.Messages {
			messages = append(messages, Message(m))
		}
		return resp.NextPageToken, nil
	})
	return messages, err
}

// DeliveryState is a Delivery's state, as the Delivery API gives it.
type DeliveryState string

// The states of a Delivery (R-13).
const (
	StatePending   DeliveryState = "pending"
	StateSucceeded DeliveryState = "succeeded"
	StateFailed    DeliveryState = "failed"
)

// Delivery is what the harness reads of a Delivery from the Delivery API.
type Delivery struct {
	ID         uuid.UUID
	MessageID  uuid.UUID
	EndpointID uuid.UUID
	State      DeliveryState
}

// ListDeliveries lists the Deliveries of a Message through the Tenant API, in
// the order it returns them (R-126), following next_page_token to the last
// page. It fails if a page's next_page_token is the token that asked for it.
func (t *Tenant) ListDeliveries(ctx context.Context, messageID uuid.UUID) ([]Delivery, error) {
	path := "/v1/messages/" + messageID.String() + "/deliveries"
	var deliveries []Delivery
	err := t.eachPage(path, func(query url.Values) (string, error) {
		var resp struct {
			Deliveries []struct {
				ID         uuid.UUID `json:"id"`
				MessageID  uuid.UUID `json:"message_id"`
				EndpointID uuid.UUID `json:"endpoint_id"`
				State      string    `json:"state"`
			} `json:"deliveries"`
			NextPageToken string `json:"next_page_token"`
		}
		if err := t.get(ctx, path, query, &resp); err != nil {
			return "", err
		}
		for _, d := range resp.Deliveries {
			deliveries = append(deliveries, Delivery{ID: d.ID, MessageID: d.MessageID, EndpointID: d.EndpointID, State: DeliveryState(d.State)})
		}
		return resp.NextPageToken, nil
	})
	return deliveries, err
}

// RecordedAttempt is what the Tenant API's list Attempts call gives of an
// Attempt (R-127).
type RecordedAttempt struct {
	Replay       int
	Number       int
	StatusCode   int
	LatencyMs    int64
	ResponseBody string
	Error        string
}

// ListAttempts lists the Attempts Herald recorded for a Delivery through the
// Tenant API, oldest first (R-127), following next_page_token to the last
// page.
func (t *Tenant) ListAttempts(ctx context.Context, deliveryID uuid.UUID) ([]RecordedAttempt, error) {
	path := "/v1/deliveries/" + deliveryID.String() + "/attempts"
	var attempts []RecordedAttempt
	err := t.eachPage(path, func(query url.Values) (string, error) {
		var resp struct {
			Attempts []struct {
				Replay       int    `json:"replay"`
				Number       int    `json:"number"`
				StatusCode   int    `json:"status_code"`
				LatencyMs    string `json:"latency_ms"`
				ResponseBody string `json:"response_body"`
				Error        string `json:"error"`
			} `json:"attempts"`
			NextPageToken string `json:"next_page_token"`
		}
		if err := t.get(ctx, path, query, &resp); err != nil {
			return "", err
		}
		for _, a := range resp.Attempts {
			// int64 is a string in JSON.
			latency, err := strconv.ParseInt(a.LatencyMs, 10, 64)
			if err != nil {
				return "", fmt.Errorf("GET %s: latency_ms %q: %w", path, a.LatencyMs, err)
			}
			attempts = append(attempts, RecordedAttempt{Replay: a.Replay, Number: a.Number, StatusCode: a.StatusCode, LatencyMs: latency, ResponseBody: a.ResponseBody, Error: a.Error})
		}
		return resp.NextPageToken, nil
	})
	return attempts, err
}

// eachPage calls page for each page of the list at path, the first with no
// page_token and each next with the token the one before returned, until a
// page returns none. It fails if a page returns the token that asked for it,
// which would never reach the last page.
func (t *Tenant) eachPage(path string, page func(query url.Values) (next string, err error)) error {
	token := ""
	for {
		query := url.Values{}
		if token != "" {
			query.Set("page_token", token)
		}
		next, err := page(query)
		switch {
		case err != nil:
			return err
		case next == "":
			return nil
		case next == token:
			return fmt.Errorf("GET %s: page_token %q returned itself as next_page_token", path, token)
		}
		token = next
	}
}

// GoroutineProfile returns the service's goroutine profile, in pprof's
// debug=1 text. Each request has a connection of its own, closed after it,
// so the profiles a caller compares don't count a connection kept from the
// one before.
func (s *Stack) GoroutineProfile(ctx context.Context, service string) ([]byte, error) {
	base := s.pprofURLs[service]
	if base == "" {
		return nil, fmt.Errorf("goroutine profile of %s: no pprof URL for it", service)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/debug/pprof/goroutine?debug=1", nil)
	if err != nil {
		return nil, fmt.Errorf("goroutine profile of %s: %w", service, err)
	}
	req.Close = true
	data, err := send(req)
	if err != nil {
		return nil, fmt.Errorf("goroutine profile of %s: %w", service, err)
	}
	return data, nil
}
