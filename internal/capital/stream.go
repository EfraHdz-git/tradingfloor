package capital

import (
	"context"
	"strings"
)

// The streaming API (WebSocket) uses the REST session's tokens in every
// message; these give the stream access to them.

// StreamURL is the WebSocket address for this client's environment.
func (c *Client) StreamURL() string {
	if strings.Contains(c.base, "demo") {
		return "wss://demo-api-streaming-capital.backend-capital.com/connect"
	}
	return "wss://api-streaming-capital.backend-capital.com/connect"
}

// StreamSession returns the session tokens, logging in if there is none.
func (c *Client) StreamSession(ctx context.Context) (cst, sec string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cst == "" {
		if err := c.login(ctx); err != nil {
			return "", "", err
		}
	}
	return c.cst, c.sec, nil
}

// RenewStreamSession starts a new session (after the stream was told the old
// one was revoked).
func (c *Client) RenewStreamSession(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cst, c.sec = "", ""
	return c.login(ctx)
}
