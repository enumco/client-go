package client

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/protoadapt"
	"google.golang.org/protobuf/types/known/durationpb"

	apiv1 "github.com/enumco/proto-gen-go/gen/enum/api/v1"
)

const (
	running   = apiv1.OperationState_OPERATION_STATE_RUNNING
	succeeded = apiv1.OperationState_OPERATION_STATE_SUCCEEDED
	failed    = apiv1.OperationState_OPERATION_STATE_FAILED
	cancelled = apiv1.OperationState_OPERATION_STATE_CANCELLED
)

func reasonErr(t *testing.T, code codes.Code, reason string, metadata map[string]string, retry time.Duration) error {
	t.Helper()

	details := []protoadapt.MessageV1{&errdetails.ErrorInfo{Reason: reason, Domain: reasonDomain, Metadata: metadata}}
	if retry > 0 {
		details = append(details, &errdetails.RetryInfo{RetryDelay: durationpb.New(retry)})
	}

	st, err := status.New(code, reason).WithDetails(details...)
	if err != nil {
		t.Fatal(err)
	}

	return st.Err()
}

func TestWithRequestIDLeavesCallersMessageAlone(t *testing.T) {
	req := &apiv1.CreateObjectStorageBucketRequest{Name: "a"}

	first := withRequestID(req).(*apiv1.CreateObjectStorageBucketRequest)
	if first.RequestId == "" {
		t.Fatal("no request_id was set")
	}

	if req.RequestId != "" {
		t.Error("the caller's message must not get the generated request_id")
	}

	second := withRequestID(req).(*apiv1.CreateObjectStorageBucketRequest)
	if second.RequestId == first.RequestId {
		t.Error("a second call with the same message must get a new request_id")
	}

	if second.Name != "a" {
		t.Errorf("the copy lost a field: name %q", second.Name)
	}

	req.RequestId = "mine"

	if got := withRequestID(req); got != req {
		t.Error("a message with its own request_id must be sent as it is")
	}

	list := &apiv1.ListDnsZonesRequest{}

	if got := withRequestID(list); got != list {
		t.Error("a message without a request_id field must be sent as it is")
	}

	var none *apiv1.CreateObjectStorageBucketRequest

	if got := withRequestID(none); got != proto.Message(none) {
		t.Error("a nil message must be sent as it is")
	}
}

func TestEndedAndOperationErr(t *testing.T) {
	for state, want := range map[apiv1.OperationState]bool{running: false, succeeded: true, failed: true, cancelled: true} {
		if got := Ended(&apiv1.Operation{State: state}); got != want {
			t.Errorf("Ended(%v) = %v, want %v", state, got, want)
		}
	}

	if OperationErr(&apiv1.Operation{State: succeeded}) != nil {
		t.Error("a succeeded operation is not an error")
	}

	if OperationErr(&apiv1.Operation{State: running}) != nil {
		t.Error("an open operation is not an error")
	}

	if OperationErr(&apiv1.Operation{State: cancelled}) == nil {
		t.Error("a cancelled operation is an error")
	}

	err := OperationErr(&apiv1.Operation{Id: "op-1", State: failed, Error: &apiv1.ResourceError{Reason: "NOT_EMPTY"}})
	if reason, _ := Reason(err); reason != "NOT_EMPTY" {
		t.Errorf("reason = %q, want NOT_EMPTY", reason)
	}
}

func TestReason(t *testing.T) {
	reason, metadata := Reason(reasonErr(t, codes.Aborted, "OPERATION_IN_PROGRESS", map[string]string{"operation_id": "op-1"}, 0))
	if reason != "OPERATION_IN_PROGRESS" || metadata["operation_id"] != "op-1" {
		t.Errorf("Reason = %q, %v", reason, metadata)
	}

	cancelled := OperationErr(&apiv1.Operation{Id: "op-2", State: apiv1.OperationState_OPERATION_STATE_CANCELLED})
	if reason, _ := Reason(cancelled); reason != "CANCELLED" {
		t.Errorf("Reason(cancelled operation) = %q, want CANCELLED", reason)
	}

	foreign, _ := status.New(codes.Aborted, "x").WithDetails(&errdetails.ErrorInfo{Reason: "X", Domain: "example.com"})

	for _, err := range []error{nil, errors.New("plain"), status.Error(codes.Internal, "x"), foreign.Err()} {
		if reason, _ := Reason(err); reason != "" {
			t.Errorf("Reason(%v) = %q, want empty", err, reason)
		}
	}
}

type fakeOperations struct {
	wait func(context.Context, *apiv1.WaitOperationRequest) (*apiv1.WaitOperationResponse, error)
	get  func(context.Context, *apiv1.GetOperationRequest) (*apiv1.GetOperationResponse, error)
}

func (f *fakeOperations) WaitOperation(ctx context.Context, req *apiv1.WaitOperationRequest, _ ...grpc.CallOption) (*apiv1.WaitOperationResponse, error) {
	return f.wait(ctx, req)
}

func (f *fakeOperations) GetOperation(ctx context.Context, req *apiv1.GetOperationRequest, _ ...grpc.CallOption) (*apiv1.GetOperationResponse, error) {
	return f.get(ctx, req)
}

func TestWaitOperationLongPollsUntilEnded(t *testing.T) {
	calls := 0
	c := &fakeOperations{wait: func(_ context.Context, req *apiv1.WaitOperationRequest) (*apiv1.WaitOperationResponse, error) {
		calls++
		if req.Timeout.AsDuration() > 5*time.Second {
			t.Errorf("timeout = %v, want it capped at the ctx deadline", req.Timeout.AsDuration())
		}

		state := running
		if calls == 2 {
			state = succeeded
		}

		return &apiv1.WaitOperationResponse{Operation: &apiv1.Operation{Id: req.Id, State: state}}, nil
	}}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	op, err := WaitOperation(ctx, c, &apiv1.Operation{Id: "op-1"})
	if err != nil || op.GetState() != succeeded || calls != 2 {
		t.Errorf("WaitOperation = %v, %v after %d calls; want succeeded after 2", op, err, calls)
	}
}

func TestWaitOperationGetsOperationOnTooManyWaits(t *testing.T) {
	pollInterval = time.Millisecond
	t.Cleanup(func() { pollInterval = 2 * time.Second })

	waits, gets := 0, 0
	c := &fakeOperations{
		wait: func(context.Context, *apiv1.WaitOperationRequest) (*apiv1.WaitOperationResponse, error) {
			waits++
			return nil, reasonErr(t, codes.ResourceExhausted, "TOO_MANY_WAITS", nil, 0)
		},
		get: func(_ context.Context, req *apiv1.GetOperationRequest) (*apiv1.GetOperationResponse, error) {
			gets++
			switch gets {
			case 1:
				return nil, reasonErr(t, codes.ResourceExhausted, "RATE_LIMITED", nil, time.Millisecond)
			case 2:
				return &apiv1.GetOperationResponse{Operation: &apiv1.Operation{Id: req.Id, State: running}}, nil
			}

			return &apiv1.GetOperationResponse{Operation: &apiv1.Operation{Id: req.Id, State: failed}}, nil
		},
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	op, err := WaitOperation(ctx, c, &apiv1.Operation{Id: "op-1"})
	if err != nil || op.GetState() != failed || waits != 1 || gets != 3 {
		t.Errorf("WaitOperation = %v, %v after %d waits and %d gets; want failed after 1 wait and 3 gets", op, err, waits, gets)
	}
}

func TestWaitOperationHonoursRetryInfo(t *testing.T) {
	pollInterval = time.Hour
	t.Cleanup(func() { pollInterval = 2 * time.Second })

	waits := 0
	c := &fakeOperations{wait: func(_ context.Context, req *apiv1.WaitOperationRequest) (*apiv1.WaitOperationResponse, error) {
		waits++
		if waits == 1 {
			return nil, reasonErr(t, codes.ResourceExhausted, "RATE_LIMITED", nil, time.Millisecond)
		}

		return &apiv1.WaitOperationResponse{Operation: &apiv1.Operation{Id: req.Id, State: succeeded}}, nil
	}}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	op, err := WaitOperation(ctx, c, &apiv1.Operation{Id: "op-1"})
	if err != nil || op.GetState() != succeeded || waits != 2 {
		t.Errorf("WaitOperation = %v, %v after %d waits; want succeeded after 2", op, err, waits)
	}
}

func TestWaitOperationRetriesUnavailable(t *testing.T) {
	pollInterval = time.Millisecond
	t.Cleanup(func() { pollInterval = 2 * time.Second })

	for name, unavailable := range map[string]error{
		"reason": reasonErr(t, codes.Unavailable, "UNAVAILABLE", nil, time.Millisecond),
		"bare":   status.Error(codes.Unavailable, "connection refused"),
	} {
		t.Run(name, func(t *testing.T) {
			waits := 0
			c := &fakeOperations{wait: func(_ context.Context, req *apiv1.WaitOperationRequest) (*apiv1.WaitOperationResponse, error) {
				waits++
				if waits == 1 {
					return nil, unavailable
				}

				return &apiv1.WaitOperationResponse{Operation: &apiv1.Operation{Id: req.Id, State: succeeded}}, nil
			}}

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			op, err := WaitOperation(ctx, c, &apiv1.Operation{Id: "op-1"})
			if err != nil || op.GetState() != succeeded || waits != 2 {
				t.Errorf("WaitOperation = %v, %v after %d waits; want succeeded after 2", op, err, waits)
			}
		})
	}
}

func TestWaitOperationRetriesUnavailableGet(t *testing.T) {
	pollInterval = time.Millisecond
	t.Cleanup(func() { pollInterval = 2 * time.Second })

	gets := 0
	c := &fakeOperations{
		wait: func(context.Context, *apiv1.WaitOperationRequest) (*apiv1.WaitOperationResponse, error) {
			return nil, reasonErr(t, codes.ResourceExhausted, "TOO_MANY_WAITS", nil, 0)
		},
		get: func(_ context.Context, req *apiv1.GetOperationRequest) (*apiv1.GetOperationResponse, error) {
			gets++
			if gets == 1 {
				return nil, reasonErr(t, codes.Unavailable, "UNAVAILABLE", nil, time.Millisecond)
			}

			return &apiv1.GetOperationResponse{Operation: &apiv1.Operation{Id: req.Id, State: succeeded}}, nil
		},
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	op, err := WaitOperation(ctx, c, &apiv1.Operation{Id: "op-1"})
	if err != nil || op.GetState() != succeeded || gets != 2 {
		t.Errorf("WaitOperation = %v, %v after %d gets; want succeeded after 2", op, err, gets)
	}
}

func TestWaitOperationReturnsParentZoneUnreachable(t *testing.T) {
	pollInterval = time.Millisecond
	t.Cleanup(func() { pollInterval = 2 * time.Second })

	waits := 0
	c := &fakeOperations{wait: func(context.Context, *apiv1.WaitOperationRequest) (*apiv1.WaitOperationResponse, error) {
		waits++
		return nil, reasonErr(t, codes.Unavailable, "PARENT_ZONE_UNREACHABLE", nil, 0)
	}}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	_, err := WaitOperation(ctx, c, &apiv1.Operation{Id: "op-1"})
	if reason, _ := Reason(err); reason != "PARENT_ZONE_UNREACHABLE" || waits != 1 {
		t.Errorf("WaitOperation = %v after %d waits; want PARENT_ZONE_UNREACHABLE after 1", err, waits)
	}
}

func TestWaitOperationStopsWhenCancelledWhileUnavailable(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	waits := 0
	c := &fakeOperations{wait: func(context.Context, *apiv1.WaitOperationRequest) (*apiv1.WaitOperationResponse, error) {
		waits++
		cancel()

		return nil, reasonErr(t, codes.Unavailable, "UNAVAILABLE", nil, time.Hour)
	}}

	op, err := WaitOperation(ctx, c, &apiv1.Operation{Id: "op-1"})
	if !errors.Is(err, context.Canceled) || op.GetId() != "op-1" || waits != 1 {
		t.Errorf("WaitOperation = %v, %v after %d waits; want context.Canceled after 1", op, err, waits)
	}
}

func TestWaitOperationReturnsCtxErr(t *testing.T) {
	c := &fakeOperations{wait: func(ctx context.Context, _ *apiv1.WaitOperationRequest) (*apiv1.WaitOperationResponse, error) {
		<-ctx.Done()
		return nil, status.Error(codes.DeadlineExceeded, "DEADLINE_EXCEEDED")
	}}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()

	op, err := WaitOperation(ctx, c, &apiv1.Operation{Id: "op-1"})
	if !errors.Is(err, context.DeadlineExceeded) || op.GetId() != "op-1" {
		t.Errorf("WaitOperation = %v, %v; want the last operation and context.DeadlineExceeded", op, err)
	}
}

func TestWaitOperationReturnsOtherErrors(t *testing.T) {
	c := &fakeOperations{wait: func(context.Context, *apiv1.WaitOperationRequest) (*apiv1.WaitOperationResponse, error) {
		return nil, reasonErr(t, codes.NotFound, "NOT_FOUND", nil, 0)
	}}

	if _, err := WaitOperation(t.Context(), c, &apiv1.Operation{Id: "op-1"}); status.Code(err) != codes.NotFound {
		t.Errorf("err = %v, want NotFound", err)
	}
}

func TestRetryAfterOpenOperation(t *testing.T) {
	waited := ""
	c := &fakeOperations{wait: func(_ context.Context, req *apiv1.WaitOperationRequest) (*apiv1.WaitOperationResponse, error) {
		waited = req.Id
		return &apiv1.WaitOperationResponse{Operation: &apiv1.Operation{Id: req.Id, State: succeeded}}, nil
	}}

	sends := 0
	err := RetryAfterOpenOperation(t.Context(), c, func() error {
		sends++
		if sends == 1 {
			return reasonErr(t, codes.Aborted, "OPERATION_IN_PROGRESS", map[string]string{"operation_id": "op-open"}, 0)
		}

		return nil
	})
	if err != nil || sends != 2 || waited != "op-open" {
		t.Errorf("RetryAfterOpenOperation = %v after %d sends, waited for %q; want nil after 2 sends and a wait for op-open", err, sends, waited)
	}

	other := reasonErr(t, codes.Aborted, "ETAG_MISMATCH", map[string]string{"operation_id": "op-2"}, 0)
	if err := RetryAfterOpenOperation(t.Context(), c, func() error { return other }); !errors.Is(err, other) {
		t.Errorf("err = %v, want the send error", err)
	}
}
