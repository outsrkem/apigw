// src/handler/handler_test.go
package handler

import "testing"

func TestRewritePath(t *testing.T) {
	tests := []struct {
		name       string
		rawPath    string
		reqUri     string
		backendUri string
		mode       string
		params     map[string]string
		expected   string
	}{
		{"EXACT mode", "/api/user", "/api", "http://backend", "EXACT", nil, "http://backend"},
		{"prefix matching", "/api/user/123", "/api", "http://backend", "", nil, "http://backend/user/123"},
		{"remove redundant slashes", "/api//user", "/api", "http://backend", "", nil, "http://backend/user"},
		{"trailing slash reserved", "/api/user/", "/api", "http://backend/", "", nil, "http://backend/user/"},
		{"empty raw path", "", "/api", "http://backend", "", nil, "http://backend"},
		{
			"param route replace",
			"/v1/uias/user/center/account/1cb5ded7e6a44631ae88524b20c5702c",
			"/v1/uias/user/center/account/{user_id}",
			"/v1/uias/user/center/account/{user_id}",
			"EXACT",
			map[string]string{"user_id": "1cb5ded7e6a44631ae88524b20c5702c"},
			"/v1/uias/user/center/account/1cb5ded7e6a44631ae88524b20c5702c",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := RewritePath(tt.rawPath, tt.reqUri, tt.backendUri, tt.mode, tt.params)
			if result != tt.expected {
				t.Errorf("got: %s, expected: %s", result, tt.expected)
			}
		})
	}
}
