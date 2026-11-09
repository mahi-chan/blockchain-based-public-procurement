package fabric

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/hyperledger/fabric-protos-go-apiv2/gateway"
	"github.com/hyperledger/fabric-protos-go-apiv2/peer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func gwErr(t *testing.T, code codes.Code, msg string, details ...*gateway.ErrorDetail) error {
	t.Helper()
	st := status.New(code, msg)
	for _, d := range details {
		var err error
		st, err = st.WithDetails(d)
		if err != nil {
			t.Fatal(err)
		}
	}
	return st.Err()
}

func TestErrorMessageFlattensChaincodeText(t *testing.T) {
	err := gwErr(t, codes.Aborted, "failed to endorse transaction, see attached details for more info",
		&gateway.ErrorDetail{Address: "peer0.bppa.pcbd.bd:7051", MspId: "BPPAMSP", Message: "chaincode response 500, caller role BIDDER is not REGISTRAR"},
		&gateway.ErrorDetail{Address: "peer0.bcc.pcbd.bd:8051", MspId: "BCCMSP", Message: "chaincode response 500, caller role BIDDER is not REGISTRAR"},
	)
	got := ErrorMessage(err)
	if !strings.Contains(got, "role BIDDER is not REGISTRAR") {
		t.Fatalf("chaincode text missing: %q", got)
	}
	if strings.Count(got, "caller role BIDDER") != 1 {
		t.Fatalf("identical endorser messages should be de-duplicated: %q", got)
	}
	if strings.Contains(got, "\n") {
		t.Fatalf("must be a single line: %q", got)
	}
}

func TestErrorMessageDistinctEndorserMessagesKept(t *testing.T) {
	err := gwErr(t, codes.Aborted, "x",
		&gateway.ErrorDetail{MspId: "A", Message: "first problem"},
		&gateway.ErrorDetail{MspId: "B", Message: "second problem"})
	got := ErrorMessage(err)
	if !strings.Contains(got, "first problem") || !strings.Contains(got, "second problem") {
		t.Fatalf("got %q", got)
	}
}

func TestErrorMessageTimeout(t *testing.T) {
	for _, err := range []error{context.DeadlineExceeded, fmt.Errorf("wrap: %w", context.DeadlineExceeded), gwErr(t, codes.DeadlineExceeded, "ctx")} {
		if got := ErrorMessage(err); !strings.Contains(got, "timed out") {
			t.Errorf("%v -> %q", err, got)
		}
	}
}

func TestErrorMessageUnavailable(t *testing.T) {
	got := ErrorMessage(gwErr(t, codes.Unavailable, "connection refused"))
	if !strings.Contains(got, "cannot reach") || !strings.Contains(got, "connection refused") {
		t.Fatalf("got %q", got)
	}
}

func TestErrorMessageIdentityRejected(t *testing.T) {
	got := ErrorMessage(gwErr(t, codes.PermissionDenied, "access denied: channel [procurement]"))
	if !strings.Contains(got, "identity") || !strings.Contains(got, "access denied") {
		t.Fatalf("got %q", got)
	}
}

func TestErrorMessageCommitFailure(t *testing.T) {
	err := &CommitFailure{TxID: "abc", Code: peer.TxValidationCode_ENDORSEMENT_POLICY_FAILURE}
	got := ErrorMessage(err)
	if !strings.Contains(got, "ENDORSEMENT_POLICY_FAILURE") || !strings.Contains(got, "abc") {
		t.Fatalf("got %q", got)
	}
	if !strings.Contains(got, "endorsement") {
		t.Fatalf("expected a hint: %q", got)
	}
	var cf *CommitFailure
	if !errors.As(fmt.Errorf("w: %w", err), &cf) {
		t.Fatal("CommitFailure should unwrap with errors.As")
	}
}

func TestErrorMessagePlainAndNil(t *testing.T) {
	if got := ErrorMessage(errors.New("boom")); got != "boom" {
		t.Fatalf("got %q", got)
	}
	if got := ErrorMessage(nil); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestErrorMessageHintPerValidationCode(t *testing.T) {
	for code, want := range map[peer.TxValidationCode]string{
		peer.TxValidationCode_MVCC_READ_CONFLICT:    "safe to retry",
		peer.TxValidationCode_PHANTOM_READ_CONFLICT: "range",
		peer.TxValidationCode_DUPLICATE_TXID:        "already committed",
		peer.TxValidationCode_EXPIRED_CHAINCODE:     "chaincode version",
	} {
		if got := ErrorMessage(&CommitFailure{TxID: "t", Code: code}); !strings.Contains(got, want) {
			t.Errorf("%s: %q lacks %q", code, got, want)
		}
	}
	if got := ErrorMessage(&CommitFailure{TxID: "t", Code: peer.TxValidationCode_NIL_ENVELOPE}); strings.Contains(got, "(") {
		t.Errorf("unexpected hint: %q", got)
	}
}
