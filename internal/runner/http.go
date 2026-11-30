package runner

import (
	"context"
	"net"
	"net/http"
)

type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

func defaultHTTPClient() HTTPDoer {
	return &http.Client{}
}

// unixClient sends every request on the Unix socket at path, whatever the
// host of its URL, never through a proxy: a sandbox's keys socket, which
// forwards it with the credential.
func unixClient(path string) HTTPDoer {
	return &http.Client{Transport: &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
	}}
}
