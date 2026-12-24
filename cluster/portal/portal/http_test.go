/*
 * Copyright Octelium Labs, LLC. All rights reserved.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package portal

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/gorilla/websocket"
	"github.com/octelium/octelium/apis/main/corev1"
	"github.com/octelium/octelium/apis/main/metav1"
	"github.com/stretchr/testify/assert"
)

func TestGetPortalOrigins(t *testing.T) {
	type tstCase struct {
		name    string
		ns      string
		domain  string
		origins []string
	}

	for _, tst := range []tstCase{
		{
			name:   "default.cordium",
			ns:     "cordium",
			domain: "example.com",
			origins: []string{
				"https://default.cordium.example.com",
				"https://cordium.example.com",
			},
		},
		{
			name:   "default.cordium",
			ns:     "cordium",
			domain: "EXAMPLE.com",
			origins: []string{
				"https://default.cordium.example.com",
				"https://cordium.example.com",
			},
		},
		{
			name:    "us.cordium",
			ns:      "cordium",
			domain:  "example.com",
			origins: []string{"https://us.cordium.example.com"},
		},
	} {
		assert.Equal(t, tst.origins, getPortalOrigins(&corev1.Service{
			Metadata: &metav1.Metadata{Name: tst.name},
			Status: &corev1.Service_Status{
				NamespaceRef: &metav1.ObjectReference{Name: tst.ns},
			},
		}, tst.domain), "name: %s domain: %s", tst.name, tst.domain)
	}
}

func TestHandleConnectOrigin(t *testing.T) {
	s := newTestConnectSrv(t)

	for _, origin := range []string{
		"https://cordium.example.com",
		"https://CORDIUM.example.com",
	} {
		conn, _, err := s.dial(origin)
		assert.Nil(t, err, "origin: %s", origin)
		conn.Close()
	}

	for _, origin := range []string{
		"",
		"null",
		"https://example.com",
		"https://abc.cordium.example.com",
		"https://port_3000_abc.cordium.example.com",
		"https://api_abc.cordium.example.com",
		"https://abc.us.cordium.example.com",
		"https://cordium.example.com.evil.org",
		"https://evil-cordium.example.com",
		"https://cordium.example.com@evil.org",
		"https://cordium.example.com:8443",
		"https://cordium.example.com/",
		"http://cordium.example.com",
	} {
		_, resp, err := s.dial(origin)
		assert.ErrorIs(t, err, websocket.ErrBadHandshake, "origin: %s", origin)
		assert.Equal(t, http.StatusForbidden, resp.StatusCode, "origin: %s", origin)
	}
}

func TestHandleIndexHeaders(t *testing.T) {
	s := &Server{
		clusterDomain: "example.com",
		rootURL:       "https://cordium.example.com",
	}

	req := httptest.NewRequest("GET", "https://cordium.example.com/", nil)
	w := httptest.NewRecorder()

	s.handleIndex(w, req)

	resp := w.Result()
	defer resp.Body.Close()
	assert.Empty(t, resp.Cookies())
	assert.Equal(t, 200, resp.StatusCode)
	assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
	assert.Equal(t, "DENY", resp.Header.Get("X-Frame-Options"))
	assert.Equal(t, "strict-origin-when-cross-origin", resp.Header.Get("Referrer-Policy"))
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	assert.Equal(t, "text/html; charset=utf-8", resp.Header.Get("Content-Type"))
	assert.True(t, strings.Contains(resp.Header.Get("Permissions-Policy"), "camera=()"))

	csp := resp.Header.Get("Content-Security-Policy")
	assert.True(t, strings.Contains(csp, "default-src 'none'"), csp)
	assert.True(t, strings.Contains(csp, "frame-ancestors 'none'"), csp)
	assert.True(t, strings.Contains(csp, "object-src 'none'"), csp)
	assert.True(t, strings.Contains(csp, "base-uri 'none'"), csp)
	assert.True(t, strings.Contains(csp, "form-action 'self'"), csp)
	assert.False(t, strings.Contains(csp, "script-src 'self' 'unsafe-inline'"), csp)
	assert.True(t, strings.Contains(csp,
		"connect-src 'self' https://octelium-api.example.com https://*.octelium-api.example.com https://*.cordium.example.com wss://cordium.example.com"), csp)

	body, err := io.ReadAll(resp.Body)
	assert.Nil(t, err)
	assert.Contains(t, string(body), `window.__OCTELIUM_GLOBALS__ = {"cluster":{"domain":"example.com"}}`)

	nonce := regexp.MustCompile(`'nonce-([a-z0-9]+)'`).FindStringSubmatch(csp)
	assert.Equal(t, 2, len(nonce), csp)

	for _, tag := range regexp.MustCompile(`<script[^>]*>`).FindAllString(string(body), -1) {
		assert.True(t, strings.Contains(tag, fmt.Sprintf(`nonce="%s"`, nonce[1])), tag)
	}
}

func TestRenderIndex(t *testing.T) {
	s := &Server{
		clusterDomain: `example.com</script><script>alert("domain")</script>`,
	}

	blob := []byte(`<!DOCTYPE html>
<html lang="en">
  <head>
    <meta charset="UTF-8" />
    <link rel="icon" type="image/svg+xml" href="/assets/logo.svg" />
    <script>
      window.localStorage.getItem("cordium.colorScheme");
    </script>
    <script type="module" crossorigin src="/assets/index.js"></script>
    <link rel="modulepreload" href="/assets/vendor.js" />
    <link rel="stylesheet" crossorigin href="/assets/index.css">
  </head>
  <body>
    <div id="root"></div>
  </body>
</html>`)

	nonce := "abcdef0123456789abcdef01"

	out, err := s.renderIndex(blob, nonce)
	assert.Nil(t, err)

	ret := string(out)

	tags := regexp.MustCompile(`<script[^>]*>`).FindAllString(ret, -1)
	assert.Equal(t, 3, len(tags))
	for _, tag := range tags {
		assert.True(t, strings.Contains(tag, fmt.Sprintf(`nonce="%s"`, nonce)), tag)
	}

	preload := regexp.MustCompile(`<link[^>]*modulepreload[^>]*>`).FindString(ret)
	assert.True(t, strings.Contains(preload, fmt.Sprintf(`nonce="%s"`, nonce)), preload)

	stylesheet := regexp.MustCompile(`<link[^>]*stylesheet[^>]*>`).FindString(ret)
	assert.False(t, strings.Contains(stylesheet, "nonce"), stylesheet)

	assert.True(t, strings.HasPrefix(ret, "<!DOCTYPE html>"))
	assert.True(t, strings.Contains(ret, `id="root"`))

	doc, err := goquery.NewDocumentFromReader(strings.NewReader(ret))
	assert.Nil(t, err)
	script := doc.Find("script").FilterFunction(func(_ int, sel *goquery.Selection) bool {
		return strings.Contains(sel.Text(), "window.__OCTELIUM_GLOBALS__")
	})
	assert.Equal(t, 1, script.Length())
	_, globalsJSON, found := strings.Cut(script.Text(), " = ")
	assert.True(t, found)
	var globals templateGlobals
	assert.Nil(t, json.Unmarshal([]byte(globalsJSON), &globals))
	assert.Equal(t, s.clusterDomain, globals.Cluster.Domain)
}

func TestHTTPServerTimeouts(t *testing.T) {
	srv := newHTTPServer(http.NotFoundHandler())
	assert.Equal(t, time.Duration(0), srv.WriteTimeout)
	assert.Equal(t, time.Duration(0), srv.ReadTimeout)
	assert.NotEqual(t, time.Duration(0), srv.ReadHeaderTimeout)
	assert.NotEqual(t, time.Duration(0), srv.IdleTimeout)
}
