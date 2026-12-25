package netguard

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
)

type Refusal struct{ Code, Msg string }

func (r *Refusal) Error() string { return r.Msg }

const (
	CodeInvalidURL     = "webhook_url_invalid"
	CodeNotHTTPS       = "webhook_url_not_https"
	CodePrivateAddress = "webhook_url_private"
	CodeUnresolvable   = "webhook_url_unresolvable"
)

var ErrBlockedAddress = errors.New("refused to connect to a private or internal address")

type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"),
}

func Blocked(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func isLocalhost(h string) bool { return h == "localhost" || h == "127.0.0.1" || h == "::1" }

func blockedFor(ip netip.Addr, allowPrivate bool) bool {
	if allowPrivate && ip.Unmap().IsLoopback() {
		return false
	}
	return Blocked(ip)
}

func CheckURL(ctx context.Context, r Resolver, raw string, allowPrivate bool) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return &Refusal{CodeInvalidURL, "This isn't a valid web address. It should look like https://example.com/hooks."}
	}
	if u.User != nil {
		return &Refusal{CodeInvalidURL, "The address can't contain a username or password."}
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && allowPrivate && isLocalhost(host):
	default:
		return &Refusal{CodeNotHTTPS, "The address must start with https://."}
	}
	private := &Refusal{CodePrivateAddress, "This address points to a private network. Use a public address."}
	if ip, err := netip.ParseAddr(host); err == nil {
		if blockedFor(ip, allowPrivate) {
			return private
		}
		return nil
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		if allowPrivate {
			return nil
		}
		return private
	}
	ips, err := r.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return &Refusal{CodeUnresolvable, "We couldn't find this address. Check the spelling, or that its DNS record exists."}
	}
	for _, ip := range ips {
		if blockedFor(ip, allowPrivate) {
			return private
		}
	}
	return nil
}

func Control(allowPrivate bool) func(network, address string, c syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return fmt.Errorf("%w: %q", ErrBlockedAddress, address)
		}
		if blockedFor(ap.Addr(), allowPrivate) {
			return ErrBlockedAddress
		}
		return nil
	}
}
