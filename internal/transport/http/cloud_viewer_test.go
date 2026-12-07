package http

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalViewerRoutesRequireThisMachinesOwnDoor(t *testing.T) {
	f := cloudStandIn(t)
	local, _, err := f.server.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	_, phone, err := f.server.gate().auth.AddDeviceWithPermission("phone", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, method, path, credential string
		want                           int
	}{
		{"paired browser cannot send through local viewer", http.MethodPost, "/v1/cloud/viewer/actions", phone, http.StatusForbidden},
		{"machine token cannot use disabled viewer", http.MethodGet, "/v1/cloud/viewer/machines", local, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Host = "127.0.0.1:7757"
			req.Header.Set("Authorization", "Bearer "+tc.credential)
			if tc.method == http.MethodPost {
				req.Header.Set("Content-Type", "application/json")
			}
			response := httptest.NewRecorder()
			f.handler.ServeHTTP(response, req)
			if response.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", response.Code, tc.want, response.Body.String())
			}
		})
	}
}
