package rpcfiles

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"time"

	pb "example.edu/6cc545/cw1/api/files/v1"
	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/security"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// SecureClient is the Week 9 gRPC client. Each call uses mutual TLS with the
// node's own certificate, the explicit trust bundle, the host of the dialled
// address as the expected server name, and an identity check: the server's
// certificate must carry the URI SAN of the peer the caller meant to reach.
// It also sends a short-lived bearer token whose subject is this node.
type SecureClient struct {
	Base  *tls.Config              // from security.ClientTLS; never InsecureSkipVerify
	Token func() (string, error)   // issues this node's reader token
	Allow func(peerID string) bool // enrolled peers
}

// Fetch lists the catalogue of expectedPeer at address.
func (s *SecureClient) Fetch(ctx context.Context, address, expectedPeer, requester string, timeout time.Duration) (*pb.ListFilesResponse, error) {
	if s == nil || s.Base == nil || s.Token == nil || s.Allow == nil {
		return nil, status.Error(codes.Internal, "secure client is not configured")
	}
	if s.Base.InsecureSkipVerify {
		return nil, status.Error(codes.Internal, "certificate verification must stay enabled")
	}
	if !config.ValidID(expectedPeer) || !s.Allow(expectedPeer) {
		return nil, status.Error(codes.PermissionDenied, "peer is not enrolled")
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return nil, status.Error(codes.InvalidArgument, "invalid remote address")
	}
	cfg := s.Base.Clone()
	cfg.ServerName = host
	cfg.VerifyConnection = ExpectPeer(expectedPeer)
	resp, err := fetch(ctx, address, requester, timeout, credentials.NewTLS(cfg), s.Token)
	if err != nil {
		return nil, err
	}
	if resp.GetNodeId() != expectedPeer {
		return nil, status.Error(codes.PermissionDenied, "remote node_id does not match its certificate")
	}
	return resp, nil
}

// ExpectPeer returns a tls.Config.VerifyConnection hook that runs after the
// normal chain and server-name verification and accepts only a certificate
// whose spiffe identity is want.
func ExpectPeer(want string) func(tls.ConnectionState) error {
	return func(cs tls.ConnectionState) error {
		got, err := security.VerifiedPeerID(cs)
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("peer certificate identity %q, expected %q", got, want)
		}
		return nil
	}
}

// PeerIdentity returns the node identity of the verified client certificate
// on a gRPC call that arrived over TLS.
func PeerIdentity(ctx context.Context) (string, error) {
	p, ok := peer.FromContext(ctx)
	if !ok || p.AuthInfo == nil {
		return "", security.ErrUnauthenticated
	}
	info, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok {
		return "", security.ErrUnauthenticated
	}
	return security.VerifiedPeerID(info.State)
}

// Guard is the Week 9 server interceptor. Client-certificate trust alone is
// not authorisation: the caller must be an enrolled identity and must also
// present a valid reader token whose subject is that same identity.
type Guard struct {
	Validator security.TokenValidator
	Allow     func(peerID string) bool
	Self      string
}

// Unary authorises every unary call before the handler runs.
func (g Guard) Unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if err := g.check(ctx); err != nil {
		return nil, err
	}
	return handler(ctx, req)
}

func (g Guard) check(ctx context.Context) error {
	id, err := PeerIdentity(ctx)
	if err != nil {
		return status.Error(codes.Unauthenticated, "verified client certificate required")
	}
	if g.Allow == nil || !g.Allow(id) || id == g.Self {
		return status.Error(codes.PermissionDenied, "peer is not enrolled")
	}
	md, _ := metadata.FromIncomingContext(ctx)
	raw, ok := security.BearerToken(md.Get("authorization"))
	if !ok {
		return status.Error(codes.Unauthenticated, "bearer token required")
	}
	claims, err := g.Validator.Validate(raw, security.RoleReader)
	switch {
	case errors.Is(err, security.ErrForbidden):
		return status.Error(codes.PermissionDenied, "insufficient role")
	case err != nil:
		return status.Error(codes.Unauthenticated, "invalid token")
	}
	if claims.Subject != id {
		return status.Error(codes.PermissionDenied, "token subject does not match the certificate identity")
	}
	return nil
}
