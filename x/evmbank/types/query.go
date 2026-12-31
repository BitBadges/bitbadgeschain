package types

import (
	"context"
	"net/http"

	gogogrpc "github.com/cosmos/gogoproto/grpc"
	"github.com/grpc-ecosystem/grpc-gateway/runtime"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	queryServiceName = "cosmos.evm.precisebank.v1.Query"
	remainderMethod  = "/" + queryServiceName + "/Remainder"
	fracBalMethod    = "/" + queryServiceName + "/FractionalBalance"
)

// QueryServer defines the gRPC query handlers exposed under cosmos.evm.precisebank.v1.Query.
type QueryServer interface {
	Remainder(context.Context, *QueryRemainderRequest) (*QueryRemainderResponse, error)
	FractionalBalance(context.Context, *QueryFractionalBalanceRequest) (*QueryFractionalBalanceResponse, error)
}

// QueryClient defines the gRPC query client for cosmos.evm.precisebank.v1.Query.
type QueryClient interface {
	Remainder(ctx context.Context, in *QueryRemainderRequest, opts ...grpc.CallOption) (*QueryRemainderResponse, error)
	FractionalBalance(ctx context.Context, in *QueryFractionalBalanceRequest, opts ...grpc.CallOption) (*QueryFractionalBalanceResponse, error)
}

type queryClient struct {
	cc gogogrpc.ClientConn
}

// NewQueryClient returns a QueryClient backed by cc.
func NewQueryClient(cc gogogrpc.ClientConn) QueryClient {
	return &queryClient{cc: cc}
}

func (c *queryClient) Remainder(ctx context.Context, in *QueryRemainderRequest, opts ...grpc.CallOption) (*QueryRemainderResponse, error) {
	out := new(QueryRemainderResponse)
	if err := c.cc.Invoke(ctx, remainderMethod, in, out, opts...); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *queryClient) FractionalBalance(ctx context.Context, in *QueryFractionalBalanceRequest, opts ...grpc.CallOption) (*QueryFractionalBalanceResponse, error) {
	out := new(QueryFractionalBalanceResponse)
	if err := c.cc.Invoke(ctx, fracBalMethod, in, out, opts...); err != nil {
		return nil, err
	}
	return out, nil
}

// RegisterQueryServer registers srv on s under cosmos.evm.precisebank.v1.Query.
func RegisterQueryServer(s gogogrpc.Server, srv QueryServer) {
	s.RegisterService(&QueryServiceDesc, srv)
}

func handleQueryRemainder(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
	in := new(QueryRemainderRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(QueryServer).Remainder(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: remainderMethod}
	return interceptor(ctx, in, info, func(ctx context.Context, req any) (any, error) {
		return srv.(QueryServer).Remainder(ctx, req.(*QueryRemainderRequest))
	})
}

func handleQueryFractionalBalance(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
	in := new(QueryFractionalBalanceRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(QueryServer).FractionalBalance(ctx, in)
	}
	info := &grpc.UnaryServerInfo{Server: srv, FullMethod: fracBalMethod}
	return interceptor(ctx, in, info, func(ctx context.Context, req any) (any, error) {
		return srv.(QueryServer).FractionalBalance(ctx, req.(*QueryFractionalBalanceRequest))
	})
}

// QueryServiceDesc describes the cosmos.evm.precisebank.v1.Query gRPC service.
var QueryServiceDesc = grpc.ServiceDesc{
	ServiceName: queryServiceName,
	HandlerType: (*QueryServer)(nil),
	Methods: []grpc.MethodDesc{
		{MethodName: "Remainder", Handler: handleQueryRemainder},
		{MethodName: "FractionalBalance", Handler: handleQueryFractionalBalance},
	},
	Streams:  []grpc.StreamDesc{},
	Metadata: queryProtoPath,
}

var (
	// GET /cosmos/evm/precisebank/v1/remainder
	remainderHTTPPattern = runtime.MustPattern(runtime.NewPattern(
		1,
		[]int{2, 0, 2, 1, 2, 2, 2, 3, 2, 4},
		[]string{"cosmos", "evm", "precisebank", "v1", "remainder"},
		"",
		runtime.AssumeColonVerbOpt(false),
	))

	// GET /cosmos/evm/precisebank/v1/fractional_balance/{address}
	fractionalBalanceHTTPPattern = runtime.MustPattern(runtime.NewPattern(
		1,
		[]int{2, 0, 2, 1, 2, 2, 2, 3, 2, 4, 1, 0, 4, 1, 5, 5},
		[]string{"cosmos", "evm", "precisebank", "v1", "fractional_balance", "address"},
		"",
		runtime.AssumeColonVerbOpt(false),
	))
)

// RegisterQueryHandlerClient wires the REST gateway routes onto mux:
//   - GET /cosmos/evm/precisebank/v1/remainder
//   - GET /cosmos/evm/precisebank/v1/fractional_balance/{address}
func RegisterQueryHandlerClient(_ context.Context, mux *runtime.ServeMux, client QueryClient) error {
	mux.Handle("GET", remainderHTTPPattern, func(w http.ResponseWriter, req *http.Request, _ map[string]string) {
		ctx, cancel := context.WithCancel(req.Context())
		defer cancel()
		_, outbound := runtime.MarshalerForRequest(mux, req)
		rctx, err := runtime.AnnotateContext(ctx, mux, req)
		if err != nil {
			runtime.HTTPError(ctx, mux, outbound, w, req, err)
			return
		}
		var md runtime.ServerMetadata
		resp, err := client.Remainder(rctx, &QueryRemainderRequest{}, grpc.Header(&md.HeaderMD), grpc.Trailer(&md.TrailerMD))
		ctx = runtime.NewServerMetadataContext(ctx, md)
		if err != nil {
			runtime.HTTPError(ctx, mux, outbound, w, req, err)
			return
		}
		runtime.ForwardResponseMessage(ctx, mux, outbound, w, req, resp, mux.GetForwardResponseOptions()...)
	})

	mux.Handle("GET", fractionalBalanceHTTPPattern, func(w http.ResponseWriter, req *http.Request, pathParams map[string]string) {
		ctx, cancel := context.WithCancel(req.Context())
		defer cancel()
		_, outbound := runtime.MarshalerForRequest(mux, req)
		rctx, err := runtime.AnnotateContext(ctx, mux, req)
		if err != nil {
			runtime.HTTPError(ctx, mux, outbound, w, req, err)
			return
		}
		addr, ok := pathParams["address"]
		if !ok {
			runtime.HTTPError(ctx, mux, outbound, w, req, status.Errorf(codes.InvalidArgument, "missing parameter address"))
			return
		}
		var md runtime.ServerMetadata
		resp, err := client.FractionalBalance(
			rctx,
			&QueryFractionalBalanceRequest{Address: addr},
			grpc.Header(&md.HeaderMD),
			grpc.Trailer(&md.TrailerMD),
		)
		ctx = runtime.NewServerMetadataContext(ctx, md)
		if err != nil {
			runtime.HTTPError(ctx, mux, outbound, w, req, err)
			return
		}
		runtime.ForwardResponseMessage(ctx, mux, outbound, w, req, resp, mux.GetForwardResponseOptions()...)
	})

	return nil
}
