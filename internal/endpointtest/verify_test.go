package endpointtest_test

import (
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/madskrogh/herald/internal/endpointtest"
	"github.com/madskrogh/herald/internal/spec"
)

// signingVector is a row of the vectors of R-42 or R-43.
type signingVector struct {
	line                           int
	secrets                        []string
	id, timestamp, body, signature string
	at                             time.Time
}

func (v signingVector) header() http.Header {
	h := http.Header{}
	h.Set("webhook-id", v.id)
	h.Set("webhook-timestamp", v.timestamp)
	h.Set("webhook-signature", v.signature)
	return h
}

// signingVectors reads the vectors of requirement id from the spec.
func signingVectors(t *testing.T, id string) []signingVector {
	t.Helper()
	tables, err := spec.Vectors(os.DirFS("../../spec"), id)
	if err != nil {
		t.Fatal(err)
	}
	var vectors []signingVector
	for _, table := range tables {
		records, err := table.Records()
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range records {
			cell := func(column string) string {
				v, ok := spec.Backticked(r.Cells[column])
				if !ok {
					t.Fatalf("%s line %d: %s %q is not one value in backticks", id, r.Line, column, r.Cells[column])
				}
				return v
			}
			secrets := r.Cells["Signing secret"] + r.Cells["Signing secrets"]
			v := signingVector{
				line:      r.Line,
				id:        cell("`webhook-id`"),
				timestamp: cell("`webhook-timestamp`"),
				body:      cell("Body"),
				signature: cell("`webhook-signature`"),
			}
			for _, s := range strings.Split(secrets, ", ") {
				secret, ok := spec.Backticked(s)
				if !ok {
					t.Fatalf("%s line %d: secret %q is not one value in backticks", id, r.Line, s)
				}
				v.secrets = append(v.secrets, secret)
			}
			unix, err := strconv.ParseInt(v.timestamp, 10, 64)
			if err != nil {
				t.Fatalf("%s line %d: timestamp: %v", id, r.Line, err)
			}
			v.at = time.Unix(unix, 0)
			vectors = append(vectors, v)
		}
	}
	return vectors
}

// TestVerifyAcceptsTheSpecsSignatures checks that every signature in the
// vectors of R-42 and R-43 verifies with each of the secrets that made it.
func TestVerifyAcceptsTheSpecsSignatures(t *testing.T) {
	t.Parallel()
	for _, req := range []string{"R-42", "R-43"} {
		for _, v := range signingVectors(t, req) {
			for i, secret := range v.secrets {
				t.Run(req+"/line "+strconv.Itoa(v.line)+"/secret "+strconv.Itoa(i+1), func(t *testing.T) {
					t.Parallel()
					if err := endpointtest.Verify(secret, v.header(), []byte(v.body), v.at); err != nil {
						t.Errorf("Verify: %v", err)
					}
				})
			}
		}
	}
}

// errBadSecret and errBadID stand for the rejections of a secret or an ID
// that Standard Webhooks doesn't allow, which Verify gives no error value.
var (
	errBadSecret = errors.New("rejected for its secret")
	errBadID     = errors.New("rejected for its webhook-id")
)

// TestVerifyRejects changes one thing at a time in the first vector of R-42,
// which each change makes break R-42.
func TestVerifyRejects(t *testing.T) {
	t.Parallel()
	type input struct {
		secret string
		header http.Header
		body   string
		now    time.Time
	}
	v := signingVectors(t, "R-42")[0]
	other := signingVectors(t, "R-42")[2].secrets[0]
	tests := []struct {
		name   string
		change func(*input)
		// want is the error to match, if any in particular.
		want error
	}{
		{"another secret", func(in *input) { in.secret = other }, endpointtest.ErrNoMatchingSignature},
		{"secret without whsec_", func(in *input) { in.secret = strings.TrimPrefix(in.secret, "whsec_") }, nil},
		{"secret not base64", func(in *input) { in.secret = "whsec_!" }, nil},
		{"secret with no key", func(in *input) { in.secret = "whsec_" }, nil},
		{"23-byte key", func(in *input) { in.secret = "whsec_" + base64.StdEncoding.EncodeToString(make([]byte, 23)) }, errBadSecret},
		{"65-byte key", func(in *input) { in.secret = "whsec_" + base64.StdEncoding.EncodeToString(make([]byte, 65)) }, errBadSecret},
		{"id with a dot", func(in *input) { in.header.Set("webhook-id", "a.b") }, errBadID},
		{"body changed", func(in *input) { in.body += " " }, endpointtest.ErrNoMatchingSignature},
		{"id changed", func(in *input) { in.header.Set("webhook-id", v.id+"x") }, endpointtest.ErrNoMatchingSignature},
		{"no id", func(in *input) { in.header.Del("webhook-id") }, nil},
		{"no signature", func(in *input) { in.header.Del("webhook-signature") }, endpointtest.ErrNoMatchingSignature},
		{"another version", func(in *input) {
			in.header.Set("webhook-signature", "v2,"+strings.TrimPrefix(v.signature, "v1,"))
		}, endpointtest.ErrNoMatchingSignature},
		{"trailing data", func(in *input) { in.header.Set("webhook-signature", v.signature+",x") }, endpointtest.ErrNoMatchingSignature},
		// R-43: the signatures are separated by single spaces.
		{"two spaces between signatures", func(in *input) { in.header.Set("webhook-signature", "v1,x  "+v.signature) }, nil},
		{"trailing space", func(in *input) { in.header.Set("webhook-signature", v.signature+" ") }, nil},
		{"no timestamp", func(in *input) { in.header.Del("webhook-timestamp") }, endpointtest.ErrTimestamp},
		{"timestamp not in whole seconds", func(in *input) { in.header.Set("webhook-timestamp", v.timestamp+".0") }, endpointtest.ErrTimestamp},
		{"timestamp with a plus sign", func(in *input) { in.header.Set("webhook-timestamp", "+"+v.timestamp) }, endpointtest.ErrTimestamp},
		{"received over 5 minutes later", func(in *input) { in.now = v.at.Add(5*time.Minute + time.Second) }, endpointtest.ErrTimestamp},
		{"received over 5 minutes earlier", func(in *input) { in.now = v.at.Add(-5*time.Minute - time.Second) }, endpointtest.ErrTimestamp},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := input{secret: v.secrets[0], header: v.header(), body: v.body, now: v.at}
			tt.change(&in)
			err := endpointtest.Verify(in.secret, in.header, []byte(in.body), in.now)
			switch {
			case err == nil:
				t.Error("Verify = nil, want an error")
			case errors.Is(tt.want, errBadSecret) || errors.Is(tt.want, errBadID):
				// Rejected for what it is, not for the signature no longer
				// matching.
				if errors.Is(err, endpointtest.ErrNoMatchingSignature) {
					t.Errorf("Verify = %v, want it %v", err, tt.want)
				}
			case tt.want != nil && !errors.Is(err, tt.want):
				t.Errorf("Verify = %v, want %v", err, tt.want)
			}
		})
	}
}

// FuzzVerify checks that Verify accepts an Attempt only when its webhook-id,
// webhook-timestamp and body are exactly those of R-42's first vector and
// one of the signatures, separated by single spaces, is exactly the vector's,
// and that no input makes it panic.
func FuzzVerify(f *testing.F) {
	const (
		secret    = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
		id        = "msg_p5jXN8AQM9LWM0D4loKWxJek"
		timestamp = "1614265330"
		body      = `{"test": 2432232314}`
		signature = "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="
	)
	f.Add(id, timestamp, signature, body)
	f.Add(id, timestamp, "v1,x "+signature, body)
	f.Add(id, timestamp, "v1,x  "+signature, body)
	f.Add(id+".1614265330", timestamp, signature, body)
	f.Add("", "+1", ",,,", "")
	f.Fuzz(func(t *testing.T, gotID, gotTimestamp, gotSignature, gotBody string) {
		h := signingVector{id: gotID, timestamp: gotTimestamp, signature: gotSignature}.header()
		err := endpointtest.Verify(secret, h, []byte(gotBody), time.Unix(1614265330, 0))

		valid := gotID == id && gotTimestamp == timestamp && gotBody == body &&
			slices.Contains(strings.Split(gotSignature, " "), signature) &&
			!slices.Contains(strings.Split(gotSignature, " "), "")
		if valid != (err == nil) {
			t.Errorf("Verify(%q, %q, %q, %q) = %v, want valid %t", gotID, gotTimestamp, gotSignature, gotBody, err, valid)
		}
	})
}
