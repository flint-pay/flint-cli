package cli

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestDescribeOffline(t *testing.T) {
	app, stdout, stderr := testApp(t, "http://127.0.0.1:1")
	app.HTTPClient = &http.Client{Transport: listenRoundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("describe sent a request")
		return nil, nil
	})}
	for _, target := range [][]string{{"refunds", "create"}, {"refunds.create"}, {"createRefund"}} {
		stdout.Reset()
		args := append([]string{"describe", "--output", "json"}, target...)
		if code := app.Run(args); code != ExitOK {
			t.Fatalf("%v exited %d: %s %s", args, code, stdout, stderr)
		}
		var out struct{ Data commandDescription }
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		d := out.Data
		if d.Method != "POST" || d.Path != "/v1/refunds" || d.Idempotency != "required" ||
			d.Scope == nil || !d.Irreversible || len(d.ConfirmIn) != 3 ||
			!strings.Contains(d.Example, "--idempotency-key") || !strings.Contains(d.Example, "--dry-run=client") ||
			len(d.RequiredBody) == 0 || len(d.Required) == 0 || d.BodyNotes == "" {
			t.Fatalf("incomplete description: %s", stdout)
		}
	}
	stdout.Reset()
	if code := app.Run([]string{"describe", "orders", "create"}); code != ExitOK {
		t.Fatalf("human describe exited %d: %s", code, stderr)
	}
	text := strings.TrimSpace(stdout.String())
	if !strings.Contains(text, "Required body fields line_items") || !strings.HasSuffix(text, "--dry-run=client") {
		t.Fatal(text)
	}
	stdout.Reset()
	if code := app.Run([]string{"describe", "createCustomer", "-o", "json"}); code != ExitOK {
		t.Fatalf("customer description exited %d: %s", code, stderr)
	}
	var customer struct{ Data commandDescription }
	if err := json.Unmarshal(stdout.Bytes(), &customer); err != nil {
		t.Fatal(err)
	}
	const prefix = "flint customers create --input '"
	const suffix = "' --dry-run=client"
	example := customer.Data.Example
	if !strings.HasPrefix(example, prefix) || !strings.HasSuffix(example, suffix) {
		t.Fatalf("expected an inline JSON dry-run example, got %q", example)
	}
	body := strings.TrimSuffix(strings.TrimPrefix(example, prefix), suffix)
	if code := app.Run([]string{"customers", "create", "--input", body, "--dry-run=client", "-o", "json"}); code != ExitOK {
		t.Fatalf("example exited %d: %s", code, stdout)
	}

	for _, target := range []string{"unknown", "orders", "orders.create extra"} {
		if code := app.Run([]string{"describe", target}); code != ExitUsage {
			t.Fatalf("describe %q exited %d, want %d", target, code, ExitUsage)
		}
	}
}
