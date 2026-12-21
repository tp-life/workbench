package httpx

import (
	"errors"
	"net"
	"net/netip"
	"syscall"
)

// ErrPrivateAddress is returned when an outbound connection targets a loopback / private / special address.
var ErrPrivateAddress = errors.New("目标地址属于本机或内网，已被 SSRF 防护拦截")

var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
		"192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "fc00::/7", "fe80::/10", "ff00::/8", "64:ff9b::/96",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// BlockedIP reports whether ip is loopback, private, link-local (cloud metadata) or otherwise special.
func BlockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// PublicOnlyControl is a net.Dialer Control func refusing blocked addresses. It checks the resolved
// address at connect time, which also defeats DNS rebinding and redirects to internal hosts.
func PublicOnlyControl(blockErr error) func(network, address string, _ syscall.RawConn) error {
	if blockErr == nil {
		blockErr = ErrPrivateAddress
	}
	return func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip, err := netip.ParseAddr(host)
		if err != nil || BlockedIP(ip) {
			return blockErr
		}
		return nil
	}
}
