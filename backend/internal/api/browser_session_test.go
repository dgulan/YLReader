package api

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"yreader/backend/internal/service"
)

func TestBrowserSessionRequiresBothHeaders(t *testing.T) {
	p := service.BrowserPrincipal{UserID: uuid.New(), DeviceSessionID: uuid.New()}
	valid := make(http.Header)
	valid.Set(browserAccountHeader, p.UserID.String())
	valid.Set(browserDeviceHeader, p.DeviceSessionID.String())
	if browserSessionChanged(valid, p) {
		t.Fatal("matching account and device rejected")
	}
	for _, key := range []string{browserAccountHeader, browserDeviceHeader} {
		v := valid.Get(key)
		for name, values := range map[string][]string{
			"missing": nil, "empty": {""}, "different": {uuid.NewString()},
			"repeated": {v, v}, "mixed": {v, uuid.NewString()}, "combined": {v + ", " + v},
		} {
			t.Run(key+"/"+name, func(t *testing.T) {
				h := valid.Clone()
				h.Del(key)
				for _, value := range values {
					h.Add(key, value)
				}
				if !browserSessionChanged(h, p) {
					t.Fatal("invalid session headers accepted")
				}
			})
		}
	}
}
