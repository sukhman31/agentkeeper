package observe

import (
	"context"

	"google.golang.org/grpc"
)

// UnaryInterceptor is a gRPC server interceptor that increments RPCCounter
// for every unary RPC that completes.
func UnaryInterceptor(
	ctx context.Context,
	req any,
	info *grpc.UnaryServerInfo,
	handler grpc.UnaryHandler,
) (any, error) {
	resp, err := handler(ctx, req)
	RPCCounter.WithLabelValues(info.FullMethod).Inc()
	return resp, err
}
