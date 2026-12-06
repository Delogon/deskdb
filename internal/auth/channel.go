package auth

import "context"

// Channel is how a request with an API token reached the server. It is
// recorded as a token's last use.
type Channel string

const (
	// ChannelAPI is the REST API, the default.
	ChannelAPI Channel = "api"
	// ChannelMCP is the MCP endpoint /mcp.
	ChannelMCP Channel = "mcp"
	// ChannelCLI is the deskdb command-line client, which identifies itself
	// with the User-Agent deskdb-cli/<version>.
	ChannelCLI Channel = "cli"
)

type channelKey struct{}

// WithChannel marks the request as having come through c. The MCP endpoint
// sets it before it looks the token up.
func WithChannel(ctx context.Context, c Channel) context.Context {
	return context.WithValue(ctx, channelKey{}, c)
}

// ChannelFrom returns the channel the request was marked with, or ChannelAPI.
func ChannelFrom(ctx context.Context) Channel {
	if c, ok := ctx.Value(channelKey{}).(Channel); ok && c != "" {
		return c
	}
	return ChannelAPI
}
