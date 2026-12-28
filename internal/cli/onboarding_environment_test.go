package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestSignupNeedsDefaultSandboxEvenWithOnboardingAction(t *testing.T) {
	app, out, _ := signupFlowApp(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/onboarding/start", "/v1/onboarding/verify-email":
			signupFlowSuccess(t, w, r)
		case "/v1/onboarding/state":
			fmt.Fprint(w, `{"data":{"status":"needs_input","next_step":{"action_type":"advance_onboarding","owner":"integrator"}}}`)
		default:
			t.Fatalf("unexpected signup request to %s", r.URL.Path)
		}
	})
	args := append(append([]string{}, signupFlowStartArgs...), "--verification-code", "123456", "--no-input")
	exit, result := runJSON(t, app, out, args...)
	if exit == ExitOK || lookupPathValue(result, "error.code") != "INVALID_SIGNUP_RESPONSE" {
		t.Fatalf("exit=%d result=%v", exit, result)
	}
}

const sandboxAPIKeyInput = `{"name":"ci","access":"restricted","scopes":["payments.payment_intents.read"]}`

func sandboxAPIKeyServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *[]string) {
	t.Helper()
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/auth-context" {
			fmt.Fprint(w, authContextJSON("live"))
			return
		}
		requests = append(requests, r.Method+" "+r.URL.Path+" "+r.Header.Get("Idempotency-Key"))
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func TestSandboxAPIKeysCreateRoutes(t *testing.T) {
	const created = `{"data":{"api_key_id":"key_sandbox","secret_key":"flint_test_synthetic_sandbox"}}`
	path := "/v1/api-keys"
	for _, test := range []struct {
		name    string
		argv    []string
		handler func(w http.ResponseWriter, r *http.Request)
		exit    int
		code    string
		want    []string
	}{
		{
			name: "api-keys create",
			argv: []string{"api-keys", "create", "--sandbox-id", "test_01KEZF7C00JVWYYN2SBWFFSA36"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, created)
			},
			exit: ExitOK,
			want: []string{"POST " + path + " idem_sandbox_key"},
		},
		{
			name: "test-key alias",
			argv: []string{"api-keys", "create", "--sandbox-id", "test_01KEZF7C00JVWYYN2SBWFFSA36"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, created)
			},
			exit: ExitOK,
			want: []string{"POST " + path + " idem_sandbox_key"},
		},
		{
			name: "missing sandbox",
			argv: []string{"api-keys", "create", "--sandbox-id", "test_01KEZF7C00JVWYYN2SBWFFSA36"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"error":{"type":"invalid_request_error","code":"SANDBOX_NOT_FOUND","message":"Sandbox not found."}}`)
			},
			exit: ExitUnknown,
			code: "SANDBOX_NOT_FOUND",
			want: []string{"POST " + path + " idem_sandbox_key"},
		},
		{
			name: "missing route is not retried",
			argv: []string{"api-keys", "create", "--sandbox-id", "test_01KEZF7C00JVWYYN2SBWFFSA36"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"error":{"type":"request_error","code":"ROUTE_NOT_FOUND","message":"No public API route matches this request."}}`)
			},
			exit: ExitUnknown,
			code: "ROUTE_NOT_FOUND",
			want: []string{"POST " + path + " idem_sandbox_key"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, requests := sandboxAPIKeyServer(t, test.handler)
			app, out, _ := testApp(t, server.URL)
			argv := append(append([]string{}, test.argv...), "--input", sandboxAPIKeyInput, "--idempotency-key", "idem_sandbox_key", "--live", "--confirm")
			exit, result := runJSON(t, app, out, argv...)
			if exit != test.exit || (test.code != "" && lookupPathValue(result, "error.code") != test.code) {
				t.Fatalf("exit=%d result=%v", exit, result)
			}
			if !reflect.DeepEqual(*requests, test.want) {
				t.Fatalf("requests=%v want %v", *requests, test.want)
			}
		})
	}
}

func TestSandboxAPIKeysCreateDryRunShowsRoute(t *testing.T) {
	server, requests := sandboxAPIKeyServer(t, func(w http.ResponseWriter, r *http.Request) {})
	app, out, _ := testApp(t, server.URL)
	t.Setenv("FLINT_API_KEY", "flint_live_synthetic")
	exit, result := runJSON(t, app, out, "api-keys", "create", "--sandbox-id", "test_01KEZF7C00JVWYYN2SBWFFSA36", "--input", sandboxAPIKeyInput, "--live", "--dry-run", "client")
	if exit != ExitOK || lookupPathValue(result, "data.path") != "/v1/api-keys" || len(*requests) != 0 {
		t.Fatalf("exit=%d requests=%v result=%v", exit, *requests, result)
	}
}
