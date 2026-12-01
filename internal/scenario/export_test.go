package scenario

// Matches is the harness's own filter matching, and MaxInFlight is
// max-in-flight-per-endpoint, for the traffic's coverage rules.
var (
	Matches     = matches
	MaxInFlight = maxInFlight
)

// WaitFinished and CountRecorded are the harness's reads of a Message's
// Deliveries and a Delivery's Attempts through the Tenant API.
var (
	WaitFinished  = waitFinished
	CountRecorded = countRecorded
)

// DeliveryAPI is the Tenant API's list calls the harness reads through.
type DeliveryAPI = deliveryAPI
