package rpcfiles

import (
	"context"
	"time"

	pb "example.edu/6cc545/cw1/api/files/v1"
	"example.edu/6cc545/cw1/internal/config"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// Fetch is the CW1 cleartext client. It is used only on loopback and in the
// closed Week 8 insecure-lab profile; SECURITY_MODE=required uses
// SecureClient.Fetch, and no secure path falls back to this function.
func Fetch(ctx context.Context, address, requester string, timeout time.Duration) (*pb.ListFilesResponse, error) {
	return fetch(ctx, address, requester, timeout, insecure.NewCredentials(), nil)
}

func fetch(ctx context.Context, address, requester string, timeout time.Duration, creds credentials.TransportCredentials, token func() (string, error)) (*pb.ListFilesResponse, error) {
	if ctx == nil {
		return nil, status.Error(codes.InvalidArgument, "missing context")
	}
	// The registry has already applied the node's address rule (loopback in
	// CW1, lab host names in deployment mode); here only the form is checked.
	if !config.ValidAddress(address) && !config.ValidAdvertisedAddress(address) {
		return nil, status.Error(codes.InvalidArgument, "invalid remote address")
	}
	if !config.ValidID(requester) {
		return nil, status.Error(codes.InvalidArgument, "invalid requester_id")
	}
	if timeout <= 0 {
		return nil, status.Error(codes.InvalidArgument, "timeout must be positive")
	}
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}

	opCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if token != nil {
		tok, err := token()
		if err != nil {
			return nil, status.Error(codes.Internal, "issue peer token")
		}
		opCtx = metadata.AppendToOutgoingContext(opCtx, "authorization", "Bearer "+tok)
	}

	conn, err := grpc.NewClient(
		address,
		grpc.WithTransportCredentials(creds),
		grpc.WithDefaultCallOptions(
			grpc.MaxCallSendMsgSize(4096),
			grpc.MaxCallRecvMsgSize(65536),
		),
	)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "create gRPC client: %v", err)
	}
	defer conn.Close()

	response, err := pb.NewFileServiceClient(conn).ListFiles(
		opCtx,
		&pb.ListFilesRequest{RequesterId: requester},
	)
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, status.Error(codes.Internal, "remote service returned an empty response")
	}

	return response, nil
}
