package client

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/durationpb"

	apiv1 "github.com/enumco/proto-gen-go/gen/enum/api/v1"
	reasonv1 "github.com/enumco/proto-gen-go/gen/enum/reason/v1"
)

const reasonDomain = "enum.co"

const metadataOperationID = "operation_id"

const waitSlice = 30 * time.Second

var pollInterval = 2 * time.Second

var (
	reasonRateLimited         = reasonName(reasonv1.Reason_REASON_RATE_LIMITED)
	reasonUnavailable         = reasonName(reasonv1.Reason_REASON_UNAVAILABLE)
	reasonTooManyWaits        = reasonName(reasonv1.Reason_REASON_TOO_MANY_WAITS)
	reasonOperationInProgress = reasonName(reasonv1.Reason_REASON_OPERATION_IN_PROGRESS)
)

// OperationClient is the part of an Operation service WaitOperation needs. The
// public and the internal Operation service clients both satisfy it.
type OperationClient interface {
	GetOperation(ctx context.Context, in *apiv1.GetOperationRequest, opts ...grpc.CallOption) (*apiv1.GetOperationResponse, error)
	WaitOperation(ctx context.Context, in *apiv1.WaitOperationRequest, opts ...grpc.CallOption) (*apiv1.WaitOperationResponse, error)
}

// Ended reports whether op is succeeded, failed or cancelled.
func Ended(op *apiv1.Operation) bool {
	switch op.GetState() {
	case apiv1.OperationState_OPERATION_STATE_SUCCEEDED, apiv1.OperationState_OPERATION_STATE_FAILED, apiv1.OperationState_OPERATION_STATE_CANCELLED:
		return true
	}

	return false
}

// WaitOperation waits until op has ended or ctx ends, and returns op as it then
// stands. A failed Operation is returned, not an error; see OperationErr.
func WaitOperation(ctx context.Context, c OperationClient, op *apiv1.Operation) (*apiv1.Operation, error) {
	for op != nil && !Ended(op) {
		timeout := waitSlice
		if deadline, ok := ctx.Deadline(); ok {
			timeout = min(timeout, time.Until(deadline))
		}

		if timeout <= 0 {
			<-ctx.Done()
			return op, ctx.Err()
		}

		resp, err := c.WaitOperation(ctx, &apiv1.WaitOperationRequest{Id: op.GetId(), Timeout: durationpb.New(timeout)})
		if err == nil {
			if resp.GetOperation() != nil {
				op = resp.GetOperation()
			}

			continue
		}

		if ctx.Err() != nil {
			return op, ctx.Err()
		}

		switch reason, _ := Reason(err); {
		case reason == reasonTooManyWaits:
			if op, err = pollOperation(ctx, c, op); err != nil {
				return op, err
			}
		case retryable(err):
			if err := sleep(ctx, retryDelay(err)); err != nil {
				return op, err
			}
		default:
			return op, err
		}
	}

	return op, nil
}

// pollOperation gets op for one wait slice, for a caller with too many open waits.
func pollOperation(ctx context.Context, c OperationClient, op *apiv1.Operation) (*apiv1.Operation, error) {
	until := time.Now().Add(waitSlice)
	delay := pollInterval

	for !Ended(op) && time.Now().Before(until) {
		if err := sleep(ctx, delay); err != nil {
			return op, err
		}

		resp, err := c.GetOperation(ctx, &apiv1.GetOperationRequest{Id: op.GetId()})
		if err != nil {
			if ctx.Err() != nil {
				return op, ctx.Err()
			}

			if !retryable(err) {
				return op, err
			}

			delay = retryDelay(err)

			continue
		}

		op = resp.GetOperation()
		delay = pollInterval
	}

	return op, nil
}

// retryable reports whether a failed request can be sent again after
// retryDelay. A bare UNAVAILABLE without a reason never reached the API, so it
// is retried too; one with its own reason, such as PARENT_ZONE_UNREACHABLE, is
// not.
func retryable(err error) bool {
	switch reason, _ := Reason(err); reason {
	case reasonRateLimited, reasonUnavailable:
		return true
	case "":
		return status.Code(err) == codes.Unavailable
	}

	return false
}

func retryDelay(err error) time.Duration {
	for _, d := range status.Convert(err).Details() {
		if info, ok := d.(*errdetails.RetryInfo); ok && info.GetRetryDelay().AsDuration() > 0 {
			return info.GetRetryDelay().AsDuration()
		}
	}

	return pollInterval
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// OperationError is an Operation that ended without its change taking effect.
type OperationError struct {
	Operation *apiv1.Operation
}

func (e *OperationError) Error() string {
	if e.Operation.GetState() == apiv1.OperationState_OPERATION_STATE_CANCELLED {
		return fmt.Sprintf("operation %s cancelled", e.Operation.GetId())
	}

	return fmt.Sprintf("operation %s failed: %s", e.Operation.GetId(), e.Operation.GetError().GetReason())
}

// OperationErr returns an *OperationError for a failed or cancelled Operation, else nil.
func OperationErr(op *apiv1.Operation) error {
	switch op.GetState() {
	case apiv1.OperationState_OPERATION_STATE_FAILED, apiv1.OperationState_OPERATION_STATE_CANCELLED:
		return &OperationError{Operation: op}
	}

	return nil
}

// Reason returns the reason of a failed request or Operation, e.g.
// OPERATION_IN_PROGRESS, and the values it carries. A cancelled Operation is
// CANCELLED. It is "" for any other error.
func Reason(err error) (string, map[string]string) {
	var opErr *OperationError
	if errors.As(err, &opErr) {
		if opErr.Operation.GetState() == apiv1.OperationState_OPERATION_STATE_CANCELLED {
			return "CANCELLED", nil
		}

		return opErr.Operation.GetError().GetReason(), nil
	}

	st, ok := status.FromError(err)
	if !ok || err == nil {
		return "", nil
	}

	for _, d := range st.Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok && info.GetDomain() == reasonDomain {
			return info.GetReason(), info.GetMetadata()
		}
	}

	return "", nil
}

// RetryAfterOpenOperation calls send and, while it fails with
// OPERATION_IN_PROGRESS, waits for the open Operation to end and calls send again.
func RetryAfterOpenOperation(ctx context.Context, c OperationClient, send func() error) error {
	for {
		err := send()

		reason, metadata := Reason(err)
		if reason != reasonOperationInProgress || metadata[metadataOperationID] == "" {
			return err
		}

		if _, waitErr := WaitOperation(ctx, c, &apiv1.Operation{Id: metadata[metadataOperationID]}); waitErr != nil {
			return errors.Join(err, waitErr)
		}
	}
}

// requestIDInterceptor sets a Request ID on a copy, so the caller's message can
// be reused for a different call. To retry a call safely, set request_id yourself.
func requestIDInterceptor(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	if msg, ok := req.(proto.Message); ok {
		req = withRequestID(msg)
	}

	return invoker(ctx, method, req, reply, cc, opts...)
}

func withRequestID(msg proto.Message) proto.Message {
	if !msg.ProtoReflect().IsValid() {
		return msg
	}

	fd := msg.ProtoReflect().Descriptor().Fields().ByName("request_id")
	if fd == nil || fd.Kind() != protoreflect.StringKind || msg.ProtoReflect().Get(fd).String() != "" {
		return msg
	}

	msg = proto.Clone(msg)
	msg.ProtoReflect().Set(fd, protoreflect.ValueOfString(rand.Text()))

	return msg
}

func reasonName(r reasonv1.Reason) string {
	return strings.TrimPrefix(r.String(), "REASON_")
}
