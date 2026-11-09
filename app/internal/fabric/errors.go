package fabric

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hyperledger/fabric-protos-go-apiv2/gateway"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// CommitFailure is returned when a transaction was ordered but the peers
// marked it invalid (for example ENDORSEMENT_POLICY_FAILURE).
type CommitFailure struct {
	TxID string
	Code peer.TxValidationCode
}

// validationHint explains the validation codes a client can plausibly meet.
var validationHint = map[peer.TxValidationCode]string{
	peer.TxValidationCode_ENDORSEMENT_POLICY_FAILURE: "the endorsements collected do not satisfy the endorsement policy for the keys written; check which organisations endorsed",
	peer.TxValidationCode_MVCC_READ_CONFLICT:         "another transaction changed a key this one read before it committed; nothing was written, safe to retry",
	peer.TxValidationCode_PHANTOM_READ_CONFLICT:      "another transaction changed a range this one queried before it committed; nothing was written, safe to retry",
	peer.TxValidationCode_DUPLICATE_TXID:             "this transaction ID was already committed; check the ledger before resubmitting",
	peer.TxValidationCode_EXPIRED_CHAINCODE:          "the chaincode version changed between endorsement and commit; retry",
}

func (e *CommitFailure) Error() string {
	return fmt.Sprintf("transaction %s was committed with status %s", e.TxID, e.Code)
}

// ErrorMessage flattens a gateway error into one line for CLI users. The
// gateway wraps the chaincode's own error text in gRPC status details (one per
// endorsing peer); those are extracted so callers and tests can match on the
// chaincode's message ("role", "closed", ...).
func ErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	var cf *CommitFailure
	if errors.As(err, &cf) {
		msg := cf.Error()
		if h := validationHint[cf.Code]; h != "" {
			msg += " (" + h + ")"
		}
		return msg
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timed out waiting for the Fabric gateway: " + oneLine(err.Error())
	}
	st, ok := status.FromError(err)
	if !ok {
		return oneLine(err.Error())
	}
	detail := detailText(st)
	switch st.Code() {
	case codes.DeadlineExceeded:
		return join("timed out waiting for the Fabric gateway", detail, st.Message())
	case codes.Unavailable:
		return join("cannot reach the Fabric peer (is the network up?)", detail, st.Message())
	case codes.Unauthenticated, codes.PermissionDenied:
		return join("identity rejected by the network", detail, st.Message())
	}
	if detail != "" {
		return detail
	}
	return oneLine(st.Message())
}

// detailText joins the distinct per-peer messages from the status details.
func detailText(st *status.Status) string {
	seen := map[string]bool{}
	var parts []string
	for _, d := range st.Details() {
		ed, ok := d.(*gateway.ErrorDetail)
		if !ok || ed.GetMessage() == "" {
			continue
		}
		m := oneLine(ed.GetMessage())
		if seen[m] {
			continue
		}
		seen[m] = true
		parts = append(parts, m)
	}
	return strings.Join(parts, "; ")
}

func join(prefix string, parts ...string) string {
	out := prefix
	for _, p := range parts {
		if p = oneLine(p); p != "" {
			out += ": " + p
		}
	}
	return out
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
