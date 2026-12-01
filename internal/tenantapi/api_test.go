package tenantapi_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/madskrogh/herald/internal/deliveryread"
	"github.com/madskrogh/herald/internal/deliveryreplay"
	tenantv1 "github.com/madskrogh/herald/internal/gen/herald/tenant/v1"
	"github.com/madskrogh/herald/internal/ingest"
	"github.com/madskrogh/herald/internal/ingest/ingesttest"
	"github.com/madskrogh/herald/internal/keyring"
	"github.com/madskrogh/herald/internal/natstest"
	"github.com/madskrogh/herald/internal/pgtest"
	"github.com/madskrogh/herald/internal/telemetry/telemetrytest"
	"github.com/madskrogh/herald/internal/tenantapi"
	"github.com/madskrogh/herald/internal/testmain"
)

func TestMain(m *testing.M) {
	testmain.Run(m, pgtest.Start, natstest.Start)
}

// testKeyring is a keyring with one key of 32 zero bytes, under the ID "test".
var testKeyring = "test:" + base64.StdEncoding.EncodeToString(make([]byte, 32))

// api is a Tenant API served over gRPC and REST on loopback, with a database
// of its own.
type api struct {
	store   *ingest.Store
	pool    *pgxpool.Pool
	keyring *keyring.Keyring
	conn    *grpc.ClientConn
	restURL string
	// spans records the API's spans, and checks them against the schema.
	spans *telemetrytest.Recorder
	// nc, handoffSubject and readSubjects are how the API reaches the
	// dispatchers, on NATS subjects of its own. No dispatcher is subscribed
	// until a test starts one.
	nc             *nats.Conn
	handoffSubject string
	readSubjects   deliveryread.Subjects
	replaySubject  string
	// clockOffset is added to the API's clock, so a test can make time pass.
	clockOffset atomic.Int64
}

// newAPI starts a Tenant API for t. Everything it starts stops when t
// finishes.
func newAPI(t *testing.T) *api {
	t.Helper()
	store, pool := ingesttest.NewStore(t, ingesttest.NewDatabase(t))
	kr, err := keyring.Parse(testKeyring)
	if err != nil {
		t.Fatalf("parse keyring: %v", err)
	}

	spans := telemetrytest.NewRecorder(t)
	nc := natstest.Connect(t)
	readSubjects := deliveryread.Subjects{Deliveries: natstest.Subject(t), Attempts: natstest.Subject(t)}
	replaySubject := natstest.Subject(t)
	a := &api{}
	srv := tenantapi.NewGRPCServer(store, kr, tenantapi.Config{
		TracerProvider: spans.Provider,
		Deliveries:     deliveryread.NewClient(nc, readSubjects),
		Replayer:       deliveryreplay.NewClient(nc, replaySubject),
		Now:            func() time.Time { return time.Now().Add(time.Duration(a.clockOffset.Load())) },
	}, slog.New(slog.DiscardHandler))
	var lc net.ListenConfig
	lis, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve(lis) }() // Returns nil once Stop runs.
	t.Cleanup(srv.Stop)

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("grpc client: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	gateway, err := tenantapi.NewGateway(t.Context(), conn)
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	rest := httptest.NewServer(gateway)
	t.Cleanup(rest.Close)

	a.store, a.pool, a.keyring, a.conn, a.restURL, a.spans = store, pool, kr, conn, rest.URL, spans
	a.nc, a.handoffSubject, a.readSubjects, a.replaySubject = nc, natstest.Subject(t), readSubjects, replaySubject
	return a
}

// newTenant creates a Tenant and returns an API key for it.
func (a *api) newTenant(t *testing.T, name string) string {
	t.Helper()
	tenant, err := a.store.CreateTenant(t.Context(), name)
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	key, err := a.store.CreateAPIKey(t.Context(), tenant.ID)
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	return key
}

// call is one Tenant API operation, written out for both transports, so that
// the tests pin the REST mapping as well as the gRPC method.
type call struct {
	grpcMethod string
	req        proto.Message
	httpMethod string
	path       string // REST path, with any query
	body       string // REST JSON body; empty for none
	// idempotencyKey is sent as the Idempotency-Key HTTP header or the
	// "idempotency-key" metadata; empty for none.
	idempotencyKey string
	// traceparent is sent as the "traceparent" metadata, or over REST as both
	// the Traceparent header a Tenant that traces its calls would send and
	// the Grpc-Metadata-Traceparent header, which the gateway forwards as
	// that metadata; empty for none.
	traceparent string
}

func createApplication(name string) call {
	return call{
		grpcMethod: "/herald.tenant.v1.ApplicationService/CreateApplication",
		req:        &tenantv1.CreateApplicationRequest{Name: name},
		httpMethod: http.MethodPost,
		path:       "/v1/applications",
		body:       `{"name":` + jsonString(name) + `}`,
	}
}

func getApplication(id string) call {
	return call{
		grpcMethod: "/herald.tenant.v1.ApplicationService/GetApplication",
		req:        &tenantv1.GetApplicationRequest{Id: id},
		httpMethod: http.MethodGet,
		path:       "/v1/applications/" + id,
	}
}

func listApplications(pageSize int32, pageToken string) call {
	return call{
		grpcMethod: "/herald.tenant.v1.ApplicationService/ListApplications",
		req:        &tenantv1.ListApplicationsRequest{PageSize: pageSize, PageToken: pageToken},
		httpMethod: http.MethodGet,
		path:       "/v1/applications?" + pageQuery(pageSize, pageToken),
	}
}

func createEndpoint(applicationID, endpointURL string, filter []string) call {
	body, err := json.Marshal(map[string]any{"url": endpointURL, "filter": filter})
	if err != nil {
		panic(err) // Strings always marshal.
	}
	return call{
		grpcMethod: "/herald.tenant.v1.EndpointService/CreateEndpoint",
		req:        &tenantv1.CreateEndpointRequest{ApplicationId: applicationID, Url: endpointURL, Filter: filter},
		httpMethod: http.MethodPost,
		path:       "/v1/applications/" + applicationID + "/endpoints",
		body:       string(body),
	}
}

func getEndpoint(applicationID, id string) call {
	return call{
		grpcMethod: "/herald.tenant.v1.EndpointService/GetEndpoint",
		req:        &tenantv1.GetEndpointRequest{ApplicationId: applicationID, Id: id},
		httpMethod: http.MethodGet,
		path:       "/v1/applications/" + applicationID + "/endpoints/" + id,
	}
}

func listEndpoints(applicationID string, pageSize int32, pageToken string) call {
	return call{
		grpcMethod: "/herald.tenant.v1.EndpointService/ListEndpoints",
		req:        &tenantv1.ListEndpointsRequest{ApplicationId: applicationID, PageSize: pageSize, PageToken: pageToken},
		httpMethod: http.MethodGet,
		path:       "/v1/applications/" + applicationID + "/endpoints?" + pageQuery(pageSize, pageToken),
	}
}

func createMessage(applicationID, eventType, payload, idempotencyKey string) call {
	body, err := json.Marshal(map[string]any{"application_id": applicationID, "event_type": eventType, "payload": payload})
	if err != nil {
		panic(err) // Strings always marshal.
	}
	return call{
		grpcMethod:     "/herald.tenant.v1.MessageService/CreateMessage",
		req:            &tenantv1.CreateMessageRequest{ApplicationId: applicationID, EventType: eventType, Payload: payload},
		httpMethod:     http.MethodPost,
		path:           "/v1/messages",
		body:           string(body),
		idempotencyKey: idempotencyKey,
	}
}

func getMessage(id string) call {
	return call{
		grpcMethod: "/herald.tenant.v1.MessageService/GetMessage",
		req:        &tenantv1.GetMessageRequest{Id: id},
		httpMethod: http.MethodGet,
		path:       "/v1/messages/" + id,
	}
}

func listMessages(applicationID string, pageSize int32, pageToken string) call {
	return call{
		grpcMethod: "/herald.tenant.v1.MessageService/ListMessages",
		req:        &tenantv1.ListMessagesRequest{ApplicationId: applicationID, PageSize: pageSize, PageToken: pageToken},
		httpMethod: http.MethodGet,
		path:       "/v1/applications/" + applicationID + "/messages?" + pageQuery(pageSize, pageToken),
	}
}

// pageQuery returns the query parameters of a REST list call.
func pageQuery(pageSize int32, pageToken string) string {
	q := url.Values{}
	if pageSize != 0 {
		q.Set("page_size", strconv.Itoa(int(pageSize)))
	}
	if pageToken != "" {
		q.Set("page_token", pageToken)
	}
	return q.Encode()
}

// jsonString returns s as a JSON string literal.
func jsonString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err) // A string always marshals.
	}
	return string(b)
}

// transport makes calls to the Tenant API over one protocol.
type transport struct {
	name string
	// invoke makes c with authorization as its "authorization" metadata or
	// HTTP header (none if empty), decodes a successful response into resp
	// unless resp is nil, and returns the call's gRPC status code.
	invoke func(t *testing.T, a *api, authorization string, c call, resp proto.Message) codes.Code
}

var transports = []transport{
	{name: "gRPC", invoke: invokeGRPC},
	{name: "REST", invoke: invokeREST},
}

// setup is the transport tests create the resources they need with, before
// the calls under test. Either transport would do.
var setup = transports[0]

func invokeGRPC(t *testing.T, a *api, authorization string, c call, resp proto.Message) codes.Code {
	t.Helper()
	ctx := t.Context()
	if authorization != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", authorization)
	}
	if c.idempotencyKey != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "idempotency-key", c.idempotencyKey)
	}
	if c.traceparent != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "traceparent", c.traceparent)
	}
	if resp == nil {
		// Any response decodes into Empty, as unknown fields.
		resp = &emptypb.Empty{}
	}
	err := a.conn.Invoke(ctx, c.grpcMethod, c.req, resp)
	return status.Code(err)
}

// restCodes maps the HTTP status codes the REST gateway answers with to the
// gRPC codes they stand for. An HTTP status not listed here fails the test.
var restCodes = map[int]codes.Code{
	http.StatusOK:           codes.OK,
	http.StatusBadRequest:   codes.InvalidArgument,
	http.StatusUnauthorized: codes.Unauthenticated,
	http.StatusNotFound:     codes.NotFound,
	// The gateway's default is 429, which means "slow down".
	http.StatusRequestEntityTooLarge: codes.ResourceExhausted,
	// The gateway's default is 400, which means the request itself is wrong.
	http.StatusUnprocessableEntity: codes.FailedPrecondition,
	http.StatusServiceUnavailable:  codes.Unavailable,
}

func invokeREST(t *testing.T, a *api, authorization string, c call, resp proto.Message) codes.Code {
	t.Helper()
	code, body := doREST(t, a, authorization, c)
	if code == codes.OK && resp != nil {
		if err := protojson.Unmarshal(body, resp); err != nil {
			t.Fatalf("%s %s: decode response %s: %v", c.httpMethod, c.path, body, err)
		}
	}
	return code
}

// doREST makes c over REST and returns its gRPC code and the response body.
func doREST(t *testing.T, a *api, authorization string, c call) (codes.Code, []byte) {
	t.Helper()
	var body io.Reader
	if c.body != "" {
		body = strings.NewReader(c.body)
	}
	req, err := http.NewRequestWithContext(t.Context(), c.httpMethod, a.restURL+c.path, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	if c.idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", c.idempotencyKey)
	}
	if c.traceparent != "" {
		req.Header.Set("Traceparent", c.traceparent)
		req.Header.Set("Grpc-Metadata-Traceparent", c.traceparent)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", c.httpMethod, c.path, err)
	}
	defer res.Body.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(res.Body); err != nil {
		t.Fatalf("%s %s: read response: %v", c.httpMethod, c.path, err)
	}
	code, ok := restCodes[res.StatusCode]
	if !ok {
		t.Fatalf("%s %s: unexpected HTTP status %d: %s", c.httpMethod, c.path, res.StatusCode, &buf)
	}
	return code, buf.Bytes()
}

// mustInvoke makes c with an API key and fails the test unless it succeeds.
func (tr transport) mustInvoke(t *testing.T, a *api, key string, c call, resp proto.Message) {
	t.Helper()
	if code := tr.invoke(t, a, "Bearer "+key, c, resp); code != codes.OK {
		t.Fatalf("%s: %s, want OK", c.grpcMethod, code)
	}
}
