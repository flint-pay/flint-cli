package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Check literal routes and concatenations such as "/v1/things/" + id + "/action".
// A dynamic segment stands for one public path parameter, never a whole suffix.
func TestHandwrittenPublicPaths(t *testing.T) {
	doc, err := loadOpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	normalize := func(path string) string {
		parts := strings.Split(path, "/")
		for i, part := range parts {
			if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
				parts[i] = "{}"
			}
		}
		return strings.Join(parts, "/")
	}
	known := map[string]bool{}
	for path := range doc.Paths {
		known[normalize(path)] = true
	}
	var expression func(ast.Expr) string
	expression = func(e ast.Expr) string {
		switch v := e.(type) {
		case *ast.BasicLit:
			if v.Kind == token.STRING {
				value, _ := strconv.Unquote(v.Value)
				return value
			}
		case *ast.BinaryExpr:
			if v.Op == token.ADD {
				return expression(v.X) + expression(v.Y)
			}
		case *ast.ParenExpr:
			return expression(v.X)
		}
		return "{}"
	}
	set := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("CLI sources: %v", err)
	}
	for _, filename := range files {
		if strings.HasSuffix(filename, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(set, filename, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			// The exclusion policy checks for retired paths to keep them out of the CLI.
			if fn, ok := node.(*ast.FuncDecl); ok && fn.Name.Name == "commandExclusion" {
				return false
			}
			expr, ok := node.(ast.Expr)
			if !ok {
				return true
			}
			value := strings.TrimPrefix(expression(expr), "{}")
			if !strings.HasPrefix(value, "/v1/") {
				return true
			}
			path, _, _ := strings.Cut(value, "?")
			if !strings.HasSuffix(path, "/") && !known[normalize(path)] {
				t.Errorf("%s: %s is absent from the shipped API description", set.Position(expr.Pos()), path)
			}
			return false
		})
	}
}

func TestListIdempotencyFilterGuidance(t *testing.T) {
	registry := NewRegistry()
	seen := map[string]bool{}
	for _, cmd := range registry.Commands {
		for _, arg := range cmd.Arguments {
			if arg.Query != "idempotency_key" {
				continue
			}
			seen[cmd.OperationID] = true
			args := append([]string{}, cmd.Path[1:]...)
			for _, pos := range cmd.Arguments {
				if pos.Positional > 0 {
					args = append(args, pos.IDPrefix+"fixture")
				}
			}
			_, _, _, e := parseInvocation(registry, append(args, "--idempotency-key", "saved-action"))
			if e == nil || e.ExitCode != ExitUsage || !strings.Contains(e.Message, "--filter-idempotency-key") {
				t.Errorf("%v: %v", args, e)
			}
		}
	}
	if !seen["listRefunds"] || !seen["listOrderPaymentAttempts"] {
		t.Fatal(seen)
	}
}

func TestPayHelpExplainsDeclines(t *testing.T) {
	for _, name := range []string{"orders.pay", "payment-intents.confirm", "payment-intents.capture"} {
		app, out, _ := testApp(t, "")
		cmd, _ := app.Registry.ByName(name)
		app.printCommandHelp(cmd)
		for _, text := range []string{"declined", "exit", "0", "jq -e", "payment_status", "paid"} {
			if !strings.Contains(out.String(), text) {
				t.Errorf("%s help omits %q", name, text)
			}
		}
	}
}
