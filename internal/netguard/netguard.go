// Package netguard dials the outbound connections made on behalf of the users, e.g. the HTTP requests of the workflows and the webhook deliveries,
// only to the public addresses and the networks allowed by the system settings.
package netguard

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"syscall"
	"time"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/shortcut/script"
)

// Allowlist returns the non-public networks allowed by the system settings; none are allowed if the settings can not be read.
func Allowlist(ctx context.Context, settings db.SettingsStore) []netip.Prefix {
	if settings == nil {
		return nil
	}
	s, err := settings.GetSystem(ctx)
	if err != nil {
		return nil
	}
	networks, _ := db.ParseNetworkAllowlist(s.NetworkAllowlist)
	return networks
}

// BlockedError means the address is neither public nor in the network allowlist.
type BlockedError struct {
	Addr netip.Addr
}

func (e *BlockedError) Error() string {
	return fmt.Sprintf("the address %s is not public and is not in the network allowlist", e.Addr)
}

// Dialer only connects to public addresses and the given networks; Control checks the resolved IP of every connection to block DNS rebinding.
func Dialer(networks []netip.Prefix) *net.Dialer {
	return &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		addr, err := netip.ParseAddr(host)
		if err != nil {
			return err
		}
		addr = addr.Unmap()
		if script.IsPublicAddr(addr) {
			return nil
		}
		for _, prefix := range networks {
			if prefix.Contains(addr) {
				return nil
			}
		}
		return &BlockedError{Addr: addr}
	}}
}
