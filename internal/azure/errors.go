package azure

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ErrNoCredential means that no supported Azure login is available.
var ErrNoCredential = errors.New("no supported Azure login found; sign in with 'az login' or 'Connect-AzAccount'")

// APIError is a structured HTTP error returned by the Azure REST API.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("HTTP %d: %s - %s", e.StatusCode, e.Code, e.Message)
}

// WidenRequiredError reports that Azure refused an activation at a resource
// group or at a resource in one. An activation at Wider grants more than the
// caller requested, so only the user may choose it.
type WidenRequiredError struct {
	// Requested is the ARM scope that Azure refused.
	Requested string
	// Wider is the ARM scope of the subscription that holds Requested.
	Wider string
	Err   error
}

func (e *WidenRequiredError) Error() string {
	return fmt.Sprintf("Azure refused activation at %s; the wider scope is the whole subscription %s: %v", e.Requested, e.Wider, e.Err)
}

func (e *WidenRequiredError) Unwrap() error { return e.Err }

func errorFromResponse(resp *http.Response) *APIError {
	defer resp.Body.Close()
	body, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return &APIError{StatusCode: resp.StatusCode, Message: "<read error>"}
	}
	if len(body) == 0 {
		return &APIError{StatusCode: resp.StatusCode, Message: "empty response body"}
	}
	var azErr struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &azErr) == nil && azErr.Error.Code != "" {
		return &APIError{StatusCode: resp.StatusCode, Code: azErr.Error.Code, Message: azErr.Error.Message}
	}
	return &APIError{StatusCode: resp.StatusCode, Message: strings.TrimSpace(string(body))}
}
