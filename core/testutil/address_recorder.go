package testutil

import (
	"net/http"
	"net/url"
)

type AddressRecorder struct {
	Target    *url.URL
	Addresses []string
	Headers   []http.Header
}

func (r *AddressRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.Addresses = append(r.Addresses, req.URL.String())
	r.Headers = append(r.Headers, req.Header.Clone())
	req.URL.Scheme, req.URL.Host = r.Target.Scheme, r.Target.Host
	return http.DefaultTransport.RoundTrip(req)
}
