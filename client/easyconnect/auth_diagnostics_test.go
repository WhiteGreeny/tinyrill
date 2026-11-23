package easyconnect

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mythologyli/zju-connect/internal/authdiag"
)

func TestResourceResponseDiagnosticsAndSessionErrors(t *testing.T) {
	for _, tc := range []struct {
		name, body, outcome, format string
		status                      int
		wantErr                     error
	}{
		{"resources", `<Resource><Rcs><Rc name="PRIVATE"/></Rcs></Resource>`, "resources_received", "", 200, nil},
		{"auth envelope", `<Auth><Message>PRIVATE</Message></Auth>`, "missing_resource", "auth_xml", 200, ErrNoResource},
		{"unknown envelope", `<PRIVATE/>`, "missing_resource", "other_xml", 200, ErrNoResource},
		{"HTML", `<html>PRIVATE</html>`, "missing_resource", "html", 200, ErrNoResource},
		{"login redirect", "", "session_rejected", "", 302, ErrSessionInvalid},
		{"expired", "PRIVATE", "session_rejected", "", 401, ErrSessionInvalid},
		{"access denied", "PRIVATE", "http_error", "", 403, nil},
		{"outage", `<Auth>PRIVATE</Auth>`, "http_error", "", 503, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.status == 302 {
					if r.URL.Path == "/por/rclist.csp" {
						http.Redirect(w, r, "/por/login.csp?ticket=PRIVATE", http.StatusFound)
					} else {
						io.WriteString(w, "<html>PRIVATE</html>")
					}
					return
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer server.Close()
			var events []authdiag.Event
			c := NewClient(Options{Server: strings.TrimPrefix(server.URL, "https://"), Auth: AuthOptions{Diagnostics: func(e authdiag.Event) { events = append(events, e) }}})
			c.httpClient = server.Client()
			defer c.Close()
			err := c.loadResources()
			if (err == nil) != (tc.outcome == "resources_received") || (tc.wantErr != nil && !errors.Is(err, tc.wantErr)) {
				t.Fatalf("loadResources: %v", err)
			}
			if tc.outcome == "http_error" && (errors.Is(err, ErrSessionInvalid) || errors.Is(err, ErrNoResource)) {
				t.Fatal("ordinary HTTP failure triggered reauthentication")
			}
			wantStatus := tc.status
			if tc.status == 302 {
				wantStatus = http.StatusOK // The client follows same-origin redirects.
			}
			if len(events) != 1 || events[0].Endpoint != "/por/rclist.csp" || events[0].HTTPStatus != wantStatus || events[0].Outcome != tc.outcome || events[0].Format != tc.format {
				t.Fatalf("unexpected diagnostic: %+v", events)
			}
			data, _ := json.Marshal(events)
			if strings.Contains(string(data), "PRIVATE") {
				t.Fatalf("resource data included in diagnostic: %s", data)
			}
		})
	}
}

func TestFailedLoginRetainsDiagnosticBeforeParsing(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`<Auth result="0"><ErrorCode>9876</ErrorCode><Message>Password expired PRIVATE_VALUE</Message></Auth>`))
	}))
	defer server.Close()
	var events []authdiag.Event
	c := NewClient(Options{Server: strings.TrimPrefix(server.URL, "https://"), Auth: AuthOptions{Diagnostics: func(e authdiag.Event) { events = append(events, e) }}})
	c.httpClient = server.Client()
	defer c.Close()
	// The response intentionally lacks TwfID; diagnostics must survive even when
	// the normal parser cannot proceed, without altering that failure.
	if err := c.loginAuthAndPsw(""); err == nil {
		t.Fatal("invalid login succeeded")
	}
	if len(events) != 1 || events[0].HTTPStatus != 403 || events[0].Endpoint != "/por/login_auth.csp" {
		t.Fatalf("lost auth response: %+v", events)
	}
}
