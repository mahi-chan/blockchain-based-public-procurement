package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hyperledger/fabric-protos-go-apiv2/gateway"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// gatewayErr is shaped like what the Fabric gateway returns for a chaincode error: a status whose
// message is generic and whose details carry the chaincode's text.
func gatewayErr(t *testing.T, msg string) error {
	t.Helper()
	st, err := status.New(codes.Aborted, "failed to endorse transaction").WithDetails(&gateway.ErrorDetail{Address: "peer0:7051", MspId: "Org1MSP", Message: msg})
	if err != nil {
		t.Fatal(err)
	}
	return st.Err()
}

func TestNotApprovedReadsGatewayDetails(t *testing.T) {
	if !notApproved(gatewayErr(t, "milestone is PAID, APPROVED required")) {
		t.Error("gateway error with the chaincode message not recognised")
	}
	if notApproved(gatewayErr(t, "some other chaincode error")) {
		t.Error("unrelated gateway error recognised")
	}
	if notApproved(errors.New("MVCC_READ_CONFLICT")) {
		t.Error("transient error recognised")
	}
}

func TestIbasSkipsWhenGatewayReportsNotApproved(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"A/1": "APPROVED"}}
	m.errs["RecordPayment"] = gatewayErr(t, "milestone is PAID, APPROVED required")
	src := &fakeSource{streams: [][]event{{reqEvent("A", 1, 1)}}}
	var log lockedBuf
	runUntil(t, testIbas(t, m, src, &log), func() bool { return strings.Contains(log.String(), "no longer") })
	if n := len(payments(m.fakeLedger)); n != 1 {
		t.Fatalf("%d payment submits, want 1 (no retries)", n)
	}
}

func TestIbasPersistsBlockCursorAndResumes(t *testing.T) {
	m := &fakeMilestones{fakeLedger: newFake(), status: map[string]string{"A/1": "APPROVED", "A/2": "APPROVED"}}
	src := &fakeSource{streams: [][]event{{reqEvent("A", 1, 3), reqEvent("A", 2, 7)}}}
	var log lockedBuf
	o := testIbas(t, m, src, &log)
	o.cursorDir = filepath.Join(t.TempDir(), "state") // created 0700 by the writer
	runUntil(t, o, func() bool { return len(payments(m.fakeLedger)) == 2 })
	data, err := os.ReadFile(filepath.Join(o.cursorDir, cursorFile))
	if err != nil || string(data) != "6" { // blocks before 7 are fully processed
		t.Fatalf("cursor %q, %v", data, err)
	}
	if st, _ := os.Stat(filepath.Join(o.cursorDir, cursorFile)); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	if got := loadCursor(o.cursorDir); got != 7 {
		t.Fatalf("resume block %d, want 7", got)
	}
	if got := loadCursor(t.TempDir()); got != 0 {
		t.Fatalf("no cursor: resume block %d, want 0", got)
	}
}
