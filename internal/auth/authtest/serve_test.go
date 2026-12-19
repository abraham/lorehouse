// SPDX-License-Identifier: MIT

package authtest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestServeSignInPage(t *testing.T) {
	p, err := Serve("127.0.0.1:0", "http://127.0.0.1:18081/", map[string]Grant{"ada": {Sub: "ada", Groups: []string{"admins"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	base := "http://" + p.Listener.Addr().String()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	resp, err := http.Get(base + "/.well-known/openid-configuration")
	if err != nil {
		t.Fatal(err)
	}
	var disc map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&disc)
	_ = resp.Body.Close()
	if disc["issuer"] != "http://127.0.0.1:18081" || disc["authorization_endpoint"] != "http://127.0.0.1:18081/authorize" {
		t.Errorf("discovery = %v", disc)
	}

	q := url.Values{"response_type": {"code"}, "client_id": {ClientID}, "redirect_uri": {"http://localhost:18080/auth/callback"},
		"state": {"s"}, "nonce": {"n"}, "code_challenge": {"c"}, "code_challenge_method": {"S256"}}
	resp, err = http.Get(base + "/authorize?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(page), "Sign in as ada") {
		t.Fatalf("sign-in page = %s", page)
	}
	q.Set("user", "ada")
	resp, err = noRedirect.Get(base + "/authorize/approve?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusFound || loc.Path != "/auth/callback" || loc.Query().Get("state") != "s" || loc.Query().Get("code") == "" {
		t.Errorf("approve = %d %s", resp.StatusCode, loc)
	}
	resp, err = noRedirect.Get(base + "/logout?post_logout_redirect_uri=" + url.QueryEscape("http://localhost:18080/"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.Header.Get("Location") != "http://localhost:18080/" {
		t.Errorf("logout = %q", resp.Header.Get("Location"))
	}
}
