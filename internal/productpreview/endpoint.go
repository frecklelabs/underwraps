package productpreview

import (
	"net"
	"net/netip"
	"regexp"
	"strings"
)

var serviceLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func ListenIPv4(address string) (net.Listener, error) {
	return listenIPv4(address, net.Listen)
}

func listenIPv4(address string, listen func(string, string) (net.Listener, error)) (net.Listener, error) {
	return listen("tcp4", address)
}

func ValidServiceEndpoint(listen, host string) bool {
	address, err := netip.ParseAddrPort(listen)
	if err != nil || !address.Addr().Is4() || address.Port() == 0 || len(host) > 253 {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if !serviceLabel.MatchString(label) {
			return false
		}
	}
	return true
}
