// Package netguard is the one place the HTTP transports that build their own take their dial
// function from, so that a test binary can replace it (see internal/testutil/dialguard).
// Production never replaces it.
package netguard

import (
	"context"
	"net"
)

// DialFunc has the signature of net.Dialer.DialContext and of http.Transport.DialContext.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

var dial DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
	return Dialer(ctx).DialContext(ctx, network, addr)
}

// Set replaces the dial function and returns the one it replaced. Only test code calls it.
func Set(f DialFunc) DialFunc {
	old := dial
	dial = f
	return old
}

// DialContext dials like a zero net.Dialer, through whatever Set installed.
func DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return dial(ctx, network, addr)
}

type deviceKey struct{}

// DialOnDevice is DialContext for connections that must leave through the named network device. It binds
// on Linux only. An empty name binds nothing.
func DialOnDevice(device string) DialFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return dial(context.WithValue(ctx, deviceKey{}, device), network, addr)
	}
}

// Dialer is a zero net.Dialer, bound to the device when DialOnDevice put one in ctx. A dial function
// that replaces the default one takes its dialer from here, so that the binding stays.
func Dialer(ctx context.Context) *net.Dialer {
	dialer := &net.Dialer{}
	if device, _ := ctx.Value(deviceKey{}).(string); device != "" {
		dialer.Control = bindToDevice(device)
	}
	return dialer
}
