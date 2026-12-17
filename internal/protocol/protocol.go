// Package protocol defines the wire format shared by the server and IP client.
package protocol

// Error is a public API failure with a sanitized description.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Request binds one local CSR to an idempotent order.
type Request struct {
	ID      string `json:"request_id"`
	Account string `json:"ca_account"`
	CSR     string `json:"csr_pem"`
}

// Challenge describes one HTTP-01 response file.
type Challenge struct {
	ID            int    `json:"id"`
	Type          string `json:"type"`
	Identifier    string `json:"identifier"`
	Token         string `json:"token"`
	Authorization string `json:"key_authorization"`
}

// Ready confirms all challenges of a single order.
type Ready struct {
	IDs []int `json:"challenge_ids"`
}

// Status is the externally visible state of an IP order.
type Status string

// IP order states.
const (
	Ordering          Status = "ordering"
	AwaitingChallenge Status = "awaiting_challenge"
	Validating        Status = "validating"
	Finalizing        Status = "finalizing"
	Succeeded         Status = "succeeded"
	Failed            Status = "failed"
)

// Order is a snapshot of a temporary IP order.
type Order struct {
	ID         string      `json:"request_id"`
	Status     Status      `json:"status"`
	ExpiresAt  int64       `json:"expires_at"`
	ErrorCode  *string     `json:"error_code"`
	Challenges []Challenge `json:"challenges,omitempty"`
}
