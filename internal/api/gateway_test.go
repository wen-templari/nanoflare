package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/clas/nanoflare/internal/gateway"
	"github.com/clas/nanoflare/internal/nanoflare"
)

func TestNativeGateway(t *testing.T) {
	store := nanoflare.NewStore()
	routes := &gateway.Routes{}
	publisher := &hostnamePublisher{store: routes}
	service := nanoflare.NewServiceWithObjects(store, publisher, newAPIObjectStore())
	auth := nanoflare.NewControlAuthService(store, "test-secret")
	auth.SetTestHashCost(4)
	session, err := auth.Signup(nanoflare.SignupInput{Email: "owner@example.com", Password: "password", OrganizationName: "Sites"})
	if err != nil {
		t.Fatal(err)
	}
	org, err := auth.CreateOrganization(session.User.ID, nanoflare.CreateOrganizationInput{Name: "Sites"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := service.CreateApp(nanoflare.CreateAppInput{OrgID: org.ID, Name: "Public", Hostname: "app.example.com", Auth: nanoflare.AuthConfig{ProtectedRoutes: []string{"/admin/*", "/index.html"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.DeployForOrg(org.ID, app.ID, nanoflare.DeployInput{Files: []nanoflare.WorkerFile{{Path: "worker.js", Content: "export default {}"}}, Assets: []nanoflare.AssetFile{{Path: "index.html", Data: []byte("asset")}}, CompatibilityDate: "2025-12-10"})
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s|%s|%s|%s", r.URL.RequestURI(), r.Header.Get("X-Forwarded-Proto"), r.Header.Get("X-Nanoflare-User-Email"), r.Header.Get("X-Nanoflare-Actor"))
	}))
	defer upstream.Close()
	var port int
	if _, err := fmt.Sscanf(upstream.URL, "http://127.0.0.1:%d", &port); err != nil {
		t.Fatal(err)
	}
	server := NewServerWithRuntime(service, fakeAuthenticator{userInfoResult: AuthResult{Valid: true, Email: "user@example.com"}, callbackRedirectURL: "https://app.example.com/"}, nil, &recordingRuntime{port: port})
	handler := server.Ingress.Public(routes, "auth.example.com")
	check := func(host, path string, authenticated bool, status int, body string) {
		t.Helper()
		r := httptest.NewRequest("GET", "https://"+host+path, nil)
		r.Header.Set("X-Nanoflare-User-Email", "spoofed")
		r.Header.Set("X-Nanoflare-Actor", "untrusted")
		r.Header.Set("X-Forwarded-Proto", "http")
		r.Header.Set("Accept", "application/json")
		if authenticated {
			r.Header.Set("Authorization", "Bearer accepted")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status || (body != "" && w.Body.String() != body) || w.Header().Get("X-Nanoflare-User-JWT") != "" {
			t.Fatalf("%s%s: %d %q", host, path, w.Code, w.Body.String())
		}
	}
	check("unknown.example.com", "/metrics", false, 404, "")
	check("auth.example.com", "/internal/auth/callback?code=abc", false, 302, "")
	check("auth.example.com", "/internal/auth/verify", false, 404, "")
	check("APP.example.com.:8443", "/123/a%2Fb?q=x", false, 200, "/123/a%2Fb?q=x|https||")
	check(app.Hostname, "/admin/save", false, 401, "")
	check(app.Hostname, "/admin%2Fsave", false, 401, "")
	check(app.Hostname, "/public/%2e%2e/admin/save", false, 400, "")
	check(app.Hostname, "/admin/save", true, 200, "/admin/save|https|user@example.com|")
	check(app.Hostname, "/index.html", false, 401, "")
	check(app.Hostname, "/index.html", true, 200, "asset")
	metrics := httptest.NewRecorder()
	server.ServeHTTP(metrics, httptest.NewRequest("GET", "/metrics", nil))
	if !strings.Contains(metrics.Body.String(), `nanoflare_ingress_requests_total{code="401",worker_id="`+app.ID+`"} 3`) {
		t.Fatal("missing ingress denial counter")
	}
	if err := routes.WriteRoutes(nil); err != nil {
		t.Fatal(err)
	}
	check(app.Hostname, "/", false, 404, "")
}
