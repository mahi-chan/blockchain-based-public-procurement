package main

import (
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"pcbd/internal/fabric"
)

type errKind int

const (
	errChaincode   errKind = iota // the chaincode (or the commit) refused: show its message
	errUnavailable                // anything else: gateway, peer or network trouble; show a generic notice, log the detail
)

// classify sorts an error into a chaincode refusal (user-visible text) or an outage (generic text).
func classify(err error) (string, errKind) {
	var cf *fabric.CommitFailure
	if errors.As(err, &cf) {
		return fabric.ErrorMessage(err), errChaincode
	}
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.Aborted, codes.Unknown, codes.InvalidArgument, codes.FailedPrecondition, codes.NotFound:
			return fabric.ErrorMessage(err), errChaincode
		}
	}
	return "", errUnavailable
}
