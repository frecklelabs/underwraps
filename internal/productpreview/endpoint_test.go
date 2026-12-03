package productpreview

import (
	"errors"
	"net"
	"testing"
)

func TestListenIPv4RequestsTCP4(t *testing.T) {
	for _, address := range []string{"127.0.0.1:8081", "0.0.0.0:8081"} {
		t.Run(address, func(t *testing.T) {
			bindFailure := errors.New("synthetic bind failure")
			_, err := listenIPv4(address, func(network, target string) (net.Listener, error) {
				if network != "tcp4" || target != address {
					t.Fatalf("bind requested %s %q, want tcp4 %q", network, target, address)
				}
				return nil, bindFailure
			})
			if !errors.Is(err, bindFailure) {
				t.Fatalf("listenIPv4 returned %v, want bind failure", err)
			}
		})
	}
}
