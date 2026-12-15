package client

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/wendaining/cloudlet/internal/apigen"
)

// CheckAgentEndpoint prevents an unattended runner from forwarding session
// credentials over plaintext networks. Loopback is used for local development.
func (c *Client) CheckAgentEndpoint() error {
	host := c.endpoint.Hostname()
	if c.endpoint.Scheme == "https" || strings.EqualFold(host, "localhost") {
		return nil
	}
	address, err := netip.ParseAddr(host)
	if err != nil || !address.IsLoopback() {
		return errors.New("agent authentication requires HTTPS or a loopback address")
	}
	return nil
}

// Login keeps the new session in memory for the lifetime of this client.
func (c *Client) Login(ctx context.Context, email, password string) error {
	if err := c.CheckAgentEndpoint(); err != nil {
		return err
	}
	if strings.TrimSpace(email) == "" || password == "" {
		return errors.New("provide email and password")
	}
	if c.cookie != "" {
		return errors.New("a session is already configured")
	}
	response, err := c.api.LoginWithResponse(ctx, apigen.LoginRequest{Email: email, Password: password})
	if err != nil {
		return fmt.Errorf("log in: %w", err)
	}
	if response.JSON200 == nil {
		return workResponseError("log in", response)
	}
	for _, cookie := range response.HTTPResponse.Cookies() {
		if strings.HasPrefix(cookie.Name, "cloudlet_") && strings.HasSuffix(cookie.Name, "_session") && cookie.Value != "" && cookie.HttpOnly {
			return c.SetSessionCookie(cookie.Name + "=" + cookie.Value)
		}
	}
	return errors.New("login did not return a Cloudlet session")
}
