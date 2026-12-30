package llm

import (
	"errors"
	"net/http"

	"github.com/trick77/toolkit/llmwire"
)

// ErrEndedEarly is an answer the endpoint cut or refused on its own terms: a
// content filter, a refusal, the answer cap under FailOnCut.
var ErrEndedEarly = errors.New("chat ended early")

// finishNetworkError is Z.ai's finish_reason for its own broken connection: an
// outage in the shape of an early end.
const finishNetworkError = "network_error"

// IsPromptFault reports whether err is about what was sent, so that sending it
// again rarely helps. Everything else (auth, quota, rate limit, 5xx, network)
// hits every prompt alike and passes. A 400 counts: providers also refuse
// content that way.
func IsPromptFault(err error) bool {
	if errors.Is(err, ErrEndedEarly) {
		return true
	}
	var apiErr *llmwire.APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest
}
