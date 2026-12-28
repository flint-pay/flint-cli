package cli

import (
	"strings"
	"testing"
)

// Enumerate the contract independently of response masking, including errors
// and marked descendants of fields that are themselves masked as a whole.
func TestCatalogSecretClasses(t *testing.T) {
	classes := secretClasses()
	if len(classes) != strings.Count(strings.TrimSpace(secretTable), "\n") {
		t.Fatal("duplicate secret field")
	}
	want := map[string]bool{
		"getInvoicePDF.content_base64": true, "getMeInvoicePDF.content_base64": true,
		"authorizePartnerInstall.url": true, "CheckoutGiftCardChallenge.url": true, "NextAction.url": true,
	}
	doc, err := loadOpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	var inspect func(string, any)
	inspect = func(owner string, schema any) {
		// Fail even on a marker outside properties, which needs an explicit
		// review of how the CLI addresses it and its containing value.
		markers, classified := 0, 0
		walkJSONSchemas(schema, func(node map[string]any) {
			if node["x-flint-secret"] == true || node["format"] == "password" {
				markers++
			}
			for name, child := range mcpObject(node["properties"]) {
				property := mcpObject(child)
				if property["x-flint-secret"] == true || property["format"] == "password" {
					classified++
				} else if !mcpSecretField(name) && !(name == "api_key" && property["type"] == "string") {
					continue
				}
				want[owner+"."+name] = true
			}
		})
		if markers != classified {
			t.Errorf("%s has a secret outside a named property", owner)
		}
		refs := map[string]bool{}
		collectComponentRefs(schema, refs)
		for name := range refs {
			if !seen[name] {
				seen[name] = true
				inspect(name, doc.Components.Schemas[name])
			}
		}
	}
	for _, methods := range doc.Paths {
		for _, op := range methods {
			for _, response := range op.Responses {
				for _, media := range mcpObject(response["content"]) {
					inspect(op.OperationID, mcpObject(media)["schema"])
				}
			}
		}
	}
	for name := range want {
		switch classes[name] {
		case "save", "mask", "link":
		default:
			t.Errorf("classify %s in testdata/secret-fields.tsv", name)
		}
	}
	for name := range classes {
		if !want[name] {
			t.Errorf("unexpected secret class for %s", name)
		}
	}
}

func TestSecretPlanAndMaskAgree(t *testing.T) {
	for _, tc := range []struct{ operation, field, class string }{
		{"createAPIKey", "secret_key", "save"},
		{"createGiftCard", "code", "save"},
		{"rotateGiftCardCode", "code", "save"},
		{"createSandbox", "secret_key", "save"},
		{"createRefund", "gift_card_codes", "save"},
		{"createPartnerApp", "client_secret", "save"},
		{"rotatePartnerAppSecret", "client_secret", "save"},
		{"createWebhookEndpoint", "secret", "save"},
		{"rotateDeliveryRateCallbackSecret", "secret", "save"},
		{"createTaxCalculationCallback", "secret", "save"},
		{"rotateTaxCalculationCallbackSecret", "secret", "save"},
		{"createCheckoutSession", "url", "link"},
		{"createInvoice", "public_url", "link"},
		{"createCustomerAccessLink", "url", "link"},
		{"createOrderAccessLink", "url", "link"},
		{"createReturnResolutionPaymentLink", "url", "link"},
		{"createCheckoutSession", "mount_secret", "mask"},
		{"createDisputeResponseSession", "client_session", "mask"},
		{"createCustomerSession", "secret", "mask"},
		{"rotateLicenseKeyKey", "key", "mask"},
		{"getInvoicePDF", "content_base64", "link"},
		{"getMeInvoicePDF", "content_base64", "link"},
		{"authorizePartnerInstall", "url", "mask"},
	} {
		t.Run(tc.operation+"."+tc.field, func(t *testing.T) {
			const private = "https://example.com/result?token=fixture"
			raw := map[string]any{"data": map[string]any{tc.field: private}}
			path := "/data/" + tc.field
			cmd := &Command{OperationID: tc.operation}
			display, fields := maskResponse(tc.operation, raw, true)
			if responseSecretPlan(tc.operation)[path] != tc.class || fields.classes[path] != tc.class || maskedField(cmd, tc.field) != (tc.class != "link") {
				t.Fatalf("plan=%v classes=%v", responseSecretPlan(tc.operation), fields.classes)
			}
			want := mcpRedacted
			if tc.class == "link" {
				want = private
			}
			if mcpObject(resourceRoot(display))[tc.field] != want {
				t.Fatalf("unexpected output %v", display)
			}
			masked, _, saved := maskMCPResult(tc.operation, raw, "")
			if mcpObject(resourceRoot(masked))[tc.field] != mcpRedacted || saved[path] != private {
				t.Fatalf("MCP %v", masked)
			}
		})
	}
}
