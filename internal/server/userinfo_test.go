package server

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	jose "github.com/go-jose/go-jose/v4"
)

func TestMCPUserInfo(t *testing.T) {
	f := newFixture(t)
	issuer := f.issuer.server.URL
	config := f.s.cfg
	config.MCPUserInfoURL = issuer + "/userinfo"
	app, err := New(oidc.ClientContext(context.Background(), f.issuer.server.Client()), config, f.store)
	if err != nil {
		t.Fatal(err)
	}
	const member = `{"sub":"second","groups":["fixture-family"]}`
	for _, test := range []struct {
		name, response string
		typ            jose.ContentType
		modify         func(map[string]any)
		corrupt        bool
		status, calls  int
	}{
		{name: "member", response: member, status: 200, calls: 1},
		{name: "media type header", typ: "application/at+JWT", response: member, status: 200, calls: 1},
		{name: "signed ID token even with both audiences", typ: "JWT", status: 401},
		{name: "wrong resource case", modify: func(c map[string]any) { c["aud"] = []string{"MCP", issuer} }, status: 401},
		{name: "issuer audience alone", modify: func(c map[string]any) { c["aud"] = issuer }, status: 401},
		{name: "missing issuer co-audience", modify: func(c map[string]any) { c["aud"] = config.MCPAudience }, status: 401},
		{name: "wrong issuer", modify: func(c map[string]any) { c["iss"] = issuer + "/" }, status: 401},
		{name: "expired", modify: func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() }, status: 401},
		{name: "missing expiry", modify: func(c map[string]any) { delete(c, "exp") }, status: 401},
		{name: "invalid signature", corrupt: true, status: 401},
		{name: "case-mismatched subject", response: `{"sub":"Second","groups":["fixture-family"]}`, status: 401, calls: 1},
		{name: "duplicate subject", response: `{"sub":"other","sub":"second","groups":["fixture-family"]}`, status: 401, calls: 1},
		{name: "missing groups", response: `{"sub":"second"}`, status: 401, calls: 1},
		{name: "null groups", response: `{"sub":"second","groups":null}`, status: 401, calls: 1},
		{name: "invalid group", response: `{"sub":"second","groups":["fixture-family",null]}`, status: 401, calls: 1},
		{name: "nonmember cannot inherit JWT groups", response: `{"sub":"second","groups":[]}`, modify: func(c map[string]any) { c["groups"] = []string{"fixture-family"} }, status: 403, calls: 1},
		{name: "trailing JSON", response: member + `{}`, status: 401, calls: 1},
		{name: "oversize", response: member + strings.Repeat(" ", userInfoLimit), status: 401, calls: 1},
		{name: "redirect", response: "redirect", status: 401, calls: 1},
		{name: "provider error", response: "error", status: 401, calls: 1},
		{name: "timeout", response: "timeout", status: 401, calls: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			claims := f.issuer.claims("second", config.MCPAudience)
			claims["aud"] = []string{config.MCPAudience, issuer}
			claims["scope"] = "openid groups"
			delete(claims, "groups")
			if test.modify != nil {
				test.modify(claims)
			}
			typ := test.typ
			if typ == "" {
				typ = "at+jwt"
			}
			bearer := f.issuer.signType(t, claims, typ)
			if test.corrupt {
				parts := strings.Split(bearer, ".")
				parts[2] = base64.RawURLEncoding.EncodeToString(make([]byte, 256))
				bearer = strings.Join(parts, ".")
			}
			var calls atomic.Int32
			f.issuer.mu.Lock()
			f.issuer.userInfo = func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodGet || r.URL.Path != "/userinfo" || r.Header.Get("Authorization") != "Bearer "+bearer || r.Header.Get("X-Forwarded-User") != "" {
					t.Error("unexpected UserInfo request")
				}
				switch test.response {
				case "redirect":
					http.Redirect(w, r, "/redirect-target", http.StatusTemporaryRedirect)
				case "error":
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
				case "timeout":
					<-r.Context().Done()
				default:
					w.Header().Set("Content-Type", "application/json")
					_, _ = fmt.Fprint(w, test.response)
				}
			}
			f.issuer.mu.Unlock()
			f.handler = app.Handler()
			f.mcp(t, bearer, "lists", map[string]any{}, test.status)
			if got := int(calls.Load()); got != test.calls {
				t.Fatalf("UserInfo requests: got %d, want %d", got, test.calls)
			}
		})
	}
	var unexpected atomic.Int32
	f.issuer.mu.Lock()
	f.issuer.userInfo = func(w http.ResponseWriter, r *http.Request) {
		unexpected.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}
	f.issuer.mu.Unlock()
	cookie, csrf := f.login(t, "second")
	f.http(t, cookie, csrf, "lists", map[string]any{}, 200)
	f.handler = f.s.Handler()
	legacy := f.issuer.sign(t, f.issuer.claims("second", config.MCPAudience))
	f.mcp(t, legacy, "lists", map[string]any{}, 200)
	if unexpected.Load() != 0 {
		t.Fatal("browser or default MCP contacted UserInfo")
	}
}

func TestMCPUserInfoEndpoint(t *testing.T) {
	const issuer = "https://issuer.example.invalid/oidc"
	const endpoint = issuer + "/userinfo"
	for _, test := range []struct {
		configured, discovered string
		valid                  bool
	}{
		{endpoint, endpoint, true},
		{endpoint, "", false},
		{endpoint, issuer + "/other", false},
		{"http://issuer.example.invalid/userinfo", "http://issuer.example.invalid/userinfo", false},
		{"https://other.example.invalid/userinfo", "https://other.example.invalid/userinfo", false},
		{"https://issuer.example.invalid:8443/userinfo", "https://issuer.example.invalid:8443/userinfo", false},
		{"https://user@issuer.example.invalid/userinfo", "https://user@issuer.example.invalid/userinfo", false},
		{endpoint + "?", endpoint + "?", false},
		{endpoint + "#", endpoint + "#", false},
	} {
		if got := validUserInfoURL(issuer, test.configured, test.discovered); got != test.valid {
			t.Errorf("endpoint %q with discovery %q: got %t, want %t", test.configured, test.discovered, got, test.valid)
		}
	}
}
