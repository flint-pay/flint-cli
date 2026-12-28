package e2e_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCatalogWriteGuards(t *testing.T) {
	bin := buildCLI(t)
	const auth = `{"data":{"auth_type":"api_key","api_key_id":"key_active","merchant_id":"mer_fixture","environment":"live","scopes":["commerce.refunds.write","commerce.orders.write","commerce.invoices.write","money_movement.payouts.write","accounts.api_keys.write"]}}`
	var authReads, writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/v1/auth-context" {
			authReads.Add(1)
			io.WriteString(w, auth)
			return
		}
		writes.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()

	for _, tc := range []struct {
		args  []string
		exit  int
		code  string
		reads int32
	}{
		{strings.Fields("refunds create --refund-type credit_note --credit-note-id cn_01J00000000000000000000000 --idempotency-key saved"), 4, "PRODUCTION_CONFIRMATION_REQUIRED", 1},
		{strings.Fields("orders pay ord_fixture --payment-source-token pi_fixture=pm_fixture --idempotency-key saved"), 4, "PRODUCTION_CONFIRMATION_REQUIRED", 1},
		{[]string{"invoices", "create", "--input", `{"type":"order","order_id":"ord_fixture","issue":{}}`, "--idempotency-key", "saved"}, 4, "PRODUCTION_CONFIRMATION_REQUIRED", 1},
		{strings.Fields("payouts create --amount 500 --currency USD --idempotency-key saved"), 4, "PRODUCTION_CONFIRMATION_REQUIRED", 1},
		{strings.Fields("api-keys revoke key_active"), 4, "PRODUCTION_CONFIRMATION_REQUIRED", 1},
		{strings.Fields("payouts create --amount 500 --currency USD --confirm"), 2, "IDEMPOTENCY_KEY_REQUIRED", 0},
	} {
		before := authReads.Load()
		exit, stdout, stderr := runBuiltCLI(t, bin, append(tc.args, "--live", "-o", "json"), "flint_live_fixture", "", server.URL, "")
		var result struct{ Error struct{ Code string } }
		if json.Unmarshal([]byte(stdout), &result) != nil || exit != tc.exit || result.Error.Code != tc.code || authReads.Load()-before != tc.reads || writes.Load() != 0 {
			t.Fatalf("%v exit=%d reads=%d writes=%d stdout=%s stderr=%s", tc.args, exit, authReads.Load()-before, writes.Load(), stdout, stderr)
		}
	}
}

func TestCatalogPaymentRetry(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/v1/auth-context" {
			fmt.Fprint(w, `{"data":{"auth_type":"api_key","merchant_id":"mer_fixture","environment":"sandbox","scopes":["commerce.orders.write"]}}`)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/v1/orders/ord_fixture/pay" || r.Header.Get("Idempotency-Key") != "saved-payment" {
			t.Errorf("unexpected request %s %s key=%q", r.Method, r.URL, r.Header.Get("Idempotency-Key"))
		}
		io.Copy(io.Discard, r.Body)
		if attempts.Add(1) == 1 {
			panic(http.ErrAbortHandler)
		}
		fmt.Fprint(w, `{"data":{"order_id":"ord_fixture","status":"paid"}}`)
	}))
	defer server.Close()
	args := strings.Fields("orders pay ord_fixture --payment-source-token pi_fixture=pm_fixture --idempotency-key saved-payment -o json")
	exit, stdout, stderr := runBuiltCLI(t, buildCLI(t), args, "flint_test_fixture", "", server.URL, "")
	if exit != 0 || attempts.Load() != 2 || !strings.Contains(stdout, "ord_fixture") {
		t.Fatalf("exit=%d attempts=%d stdout=%s stderr=%s", exit, attempts.Load(), stdout, stderr)
	}
}
