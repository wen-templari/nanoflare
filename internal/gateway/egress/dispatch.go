package egress

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/clas/nanoflare/internal/workerhttp"
)

// ForwardDispatch sends an authorized subrequest after the runtime has
// accounted for its budget and selected the trusted DNS profile.
func ForwardDispatch(w http.ResponseWriter, r *http.Request, target *url.URL, transport http.RoundTripper) {
	authorization := r.Header.Get("X-Nanoflare-Outbound-Authorization")
	out := r.Clone(r.Context())
	out.URL = target
	out.RequestURI = ""
	out.Host = target.Host
	for name := range out.Header {
		if strings.HasPrefix(strings.ToLower(name), "x-nanoflare-") {
			out.Header.Del(name)
		}
	}
	out.Header.Del("Authorization")
	if authorization != "" {
		out.Header.Set("Authorization", authorization)
	}
	out.Body = http.MaxBytesReader(w, r.Body, 10<<20)
	response, err := transport.RoundTrip(out)
	if err != nil {
		var timeout *workerhttp.HeaderTimeout
		if errors.As(err, &timeout) {
			http.Error(w, timeout.Error(), http.StatusGatewayTimeout)
		} else if errors.Is(err, ErrDestinationDenied) {
			http.Error(w, "outbound destination denied", 403)
		} else {
			http.Error(w, "outbound request failed", 502)
		}
		return
	}
	defer response.Body.Close()
	if response.StatusCode == 101 {
		http.Error(w, "outbound upgrade unavailable", 501)
		return
	}
	for name, values := range response.Header {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	io.Copy(dispatchFlushWriter{w}, response.Body)
}

type dispatchFlushWriter struct{ http.ResponseWriter }

func (w dispatchFlushWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
	return n, err
}
