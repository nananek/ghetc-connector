package mcpserver

import (
	"context"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type requestHeadersKey struct{}

func withRequestHeaders(ctx context.Context, req *mcp.CallToolRequest) context.Context {
	if req == nil {
		return ctx
	}
	extra := req.GetExtra()
	if extra == nil {
		return ctx
	}
	return context.WithValue(ctx, requestHeadersKey{}, extra.Header.Clone())
}

func requestHeaders(ctx context.Context) http.Header {
	headers, _ := ctx.Value(requestHeadersKey{}).(http.Header)
	return headers
}
