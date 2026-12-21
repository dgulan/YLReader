package api

import (
	"net/http"
	"time"
)

// Bound only small browser-auth JSON bodies. Bulk and streaming routes keep
// their existing contracts. Auth work admission happens after body parsing.
func decodeBrowserBody(w http.ResponseWriter, r *http.Request, v any, fields ...string) error {
	return decodeBrowserBodyWithin(w, r, v, 5*time.Second, fields...)
}
func decodeBrowserBodyWithin(w http.ResponseWriter, r *http.Request, v any, budget time.Duration, fields ...string) error {
	ctl := http.NewResponseController(w)
	if err := ctl.SetReadDeadline(time.Now().Add(budget)); err != nil {
		return err
	}
	err := decodeBody(http.MaxBytesReader(w, r.Body, 8192), v, fields...)
	if err != nil {
		// Do not allow a failed HTTP/1 body to keep the connection occupied by
		// post-handler draining. In HTTP/2 the deadline belongs to this stream.
		if r.ProtoMajor == 1 {
			w.Header().Set("Connection", "close")
		}
		return err
	}
	return ctl.SetReadDeadline(time.Time{})
}
