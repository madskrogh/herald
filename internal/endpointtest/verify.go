package endpointtest

// The signature check is the harness's own, written from the spec (R-42,
// R-43) and never Herald's signing code: a check that verified with the code
// that signs couldn't see a bug in it.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// timestampTolerance is how far webhook-timestamp may be from when the
// Attempt was received, either way: the tolerance of Standard Webhooks'
// libraries, which Endpoints verify with.
const timestampTolerance = 5 * time.Minute

// Errors returned by Verify.
var (
	// ErrNoMatchingSignature means no signature in webhook-signature is the
	// secret's.
	ErrNoMatchingSignature = errors.New("no matching signature")
	// ErrTimestamp means webhook-timestamp is missing, isn't whole Unix
	// seconds, or is too far from when the Attempt was received.
	ErrTimestamp = errors.New("bad webhook-timestamp")
)

// Verify checks that an Attempt received at now, with header h and the given
// body, is signed with secret as R-42 says: webhook-signature holds, among
// its signatures, separated by single spaces (R-43), "v1," and the base64 HMAC-SHA256 of
// "<webhook-id>.<webhook-timestamp>.<body>", keyed with the base64-decoded
// part of secret after "whsec_".
func Verify(secret string, h http.Header, body []byte, now time.Time) error {
	encoded, ok := strings.CutPrefix(secret, "whsec_")
	if !ok {
		return errors.New("signing secret lacks the whsec_ prefix")
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	// Standard Webhooks, which R-42 follows, takes a key of 24 to 64 bytes.
	if err != nil || len(key) < 24 || len(key) > 64 {
		// Neither the secret nor the decoding error, which may quote it.
		return errors.New("signing secret holds no base64 key of 24 to 64 bytes")
	}
	id := h.Get("webhook-id")
	// A "." would let another ID and body give the same signed content.
	if id == "" || strings.Contains(id, ".") {
		return fmt.Errorf("webhook-id %q is empty or holds a dot", id)
	}
	timestamp := h.Get("webhook-timestamp")
	unix, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || strconv.FormatInt(unix, 10) != timestamp {
		return fmt.Errorf("%w: %q is not Unix seconds", ErrTimestamp, timestamp)
	}
	if age := now.Sub(time.Unix(unix, 0)); age.Abs() > timestampTolerance {
		return fmt.Errorf("%w: %s is %s from when it was received", ErrTimestamp, timestamp, age)
	}
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "%s.%s.%s", id, timestamp, body)
	want := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
	signatures := strings.Split(h.Get("webhook-signature"), " ")
	// An empty one is a space too many (R-43).
	if len(signatures) > 1 && slices.Contains(signatures, "") {
		return errors.New("webhook-signature isn't separated by single spaces")
	}
	if !slices.Contains(signatures, want) {
		return ErrNoMatchingSignature
	}
	return nil
}
