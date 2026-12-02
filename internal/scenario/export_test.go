package scenario

// WaitFinished and CountRecorded are the harness's reads of a Message's
// Deliveries and a Delivery's Attempts through the Tenant API.
var (
	WaitFinished  = waitFinished
	CountRecorded = countRecorded
)

// DeliveryAPI is the Tenant API's list calls the harness reads through.
type DeliveryAPI = deliveryAPI
