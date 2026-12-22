package azure

import (
	"fmt"
	"strings"
)

// RefreshHint tells the user how to make new access visible to the az CLI.
const RefreshHint = "az CLI: run az account list --refresh; new access can take a few minutes"

// OutcomeKind classifies what an activation request achieved.
type OutcomeKind int

const (
	// OutcomeOther is a request Azure accepted with a status that pim does not know.
	OutcomeOther OutcomeKind = iota
	// OutcomeActivated means the role is active.
	OutcomeActivated
	// OutcomePending means Azure is still activating the role and needs no approval.
	OutcomePending
	// OutcomePendingApproval means the role stays inactive until an approver accepts.
	OutcomePendingApproval
	// OutcomeAlreadyActive means the role was active before the request.
	OutcomeAlreadyActive
	// OutcomeAlreadyRequested means an earlier request is still open.
	OutcomeAlreadyRequested
)

// Outcome is the result of an activation request that did not fail.
type Outcome struct {
	Kind OutcomeKind
	// Status is the status text from Azure. It is empty when Azure sent none.
	Status string
}

// Granted reports whether the request gave new access, now or in a moment.
func (o Outcome) Granted() bool {
	return o.Kind == OutcomeActivated || o.Kind == OutcomePending
}

// String returns a lowercase phrase for the user.
func (o Outcome) String() string {
	switch o.Kind {
	case OutcomeActivated:
		return "activated"
	case OutcomePending:
		return "requested, not active yet"
	case OutcomePendingApproval:
		return "requested, awaiting approval"
	case OutcomeAlreadyActive:
		return "already active, no change"
	case OutcomeAlreadyRequested:
		return "already requested, no change"
	default:
		return fmt.Sprintf("requested, unknown Azure status %q", o.Status)
	}
}

// outcomeFromStatus maps the request status enum of API version 2020-10-01. A
// status that ends the request without access is an error.
func outcomeFromStatus(status string) (Outcome, error) {
	kind := OutcomeOther
	switch strings.ToLower(status) {
	case "provisioned":
		kind = OutcomeActivated
	case "accepted", "pendingevaluation", "granted", "adminapproved", "pendingprovisioning", "provisioningstarted",
		"pendingexternalprovisioning", "pendingschedulecreation", "schedulecreated":
		kind = OutcomePending
	case "pendingapproval", "pendingapprovalprovisioning", "pendingadmindecision":
		kind = OutcomePendingApproval
	case "denied", "admindenied", "failed", "failedasresourceislocked", "canceled", "timedout", "invalid", "pendingrevocation", "revoked":
		return Outcome{}, fmt.Errorf("activation request: Azure returned status %s", status)
	}
	return Outcome{Kind: kind, Status: status}, nil
}
