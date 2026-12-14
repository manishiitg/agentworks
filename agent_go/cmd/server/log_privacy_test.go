package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// TestServerLogsNeverCarryMessageText guards #7991: chat messages, prompts,
// dictated text and bot replies must never reach the server log, not even as
// a short preview. Log lines carry IDs, lengths and counts instead.
func TestServerLogsNeverCarryMessageText(t *testing.T) {
	dirs := []string{".", "services", "virtual-tools", "../../pkg/voicestt", "../../internal/events"}
	var findings []string
	for _, dir := range dirs {
		findings = append(findings, scanDirForLoggedMessageText(t, dir)...)
	}
	if len(findings) > 0 {
		t.Fatalf("log calls that print message text (log len(...) instead):\n%s", strings.Join(findings, "\n"))
	}
}

// TestLogPrivacyScannerCatchesPreviews proves the scanner flags the shapes
// that leaked in #7991 and allows the length-only replacements.
func TestLogPrivacyScannerCatchesPreviews(t *testing.T) {
	src := `package x
import "log"
func f(req struct{ Query string }, chatQuery string, result struct{ Text string }) {
	log.Printf("[LATENCY_DEBUG] query_preview=%q", truncateForLog(req.Query, 80))
	log.Printf("[QUERY] query=%q", req.Query)
	logfWithContext(nil, "[STREAMING_LIFECYCLE] query=%.80s", chatQuery)
	log.Printf("[VOICE] final_text=%q", result.Text)
	log.Printf("[QUERY] query_bytes=%d", len(req.Query))
	logfWithContext(nil, "[STREAMING_LIFECYCLE] query_bytes=%d", len(chatQuery))
}`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := loggedMessageTextFindings(fset, file)
	lines := map[string]bool{}
	for _, finding := range got {
		lines[strings.Fields(finding)[0]] = true
	}
	want := map[string]bool{"x.go:4": true, "x.go:5": true, "x.go:6": true, "x.go:7": true}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("flagged lines = %v, want the four leaking lines only (4-7): %v", lines, got)
	}
}

func scanDirForLoggedMessageText(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var findings []string
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		findings = append(findings, loggedMessageTextFindings(fset, file)...)
	}
	return findings
}

// Values that hold what a person or agent wrote.
var loggedMessageTextSelectors = map[string]map[string]bool{
	"req":    {"Query": true, "Message": true, "Prompt": true},
	"msg":    {"Text": true},
	"result": {"Text": true},
}

var loggedMessageTextIdents = map[string]bool{"chatQuery": true}

var loggedMessageTextFormatMarkers = []string{"query_preview", "final_text=", "preview=%q", "query=%.", "prompt=%q"}

func isLogCall(call *ast.CallExpr) bool {
	var name, recv string
	switch fun := call.Fun.(type) {
	case *ast.SelectorExpr:
		name = fun.Sel.Name
		if id, ok := fun.X.(*ast.Ident); ok {
			recv = id.Name
		}
	case *ast.Ident:
		name = fun.Name
	default:
		return false
	}
	if recv == "fmt" || recv == "errors" {
		return false
	}
	lower := strings.ToLower(name)
	switch lower {
	case "printf", "println", "print", "infof", "warnf", "debugf", "fatalf":
		return true
	case "errorf":
		return recv != ""
	}
	return strings.HasPrefix(lower, "logf") || strings.HasSuffix(lower, "logf")
}

func loggedMessageTextFindings(fset *token.FileSet, file *ast.File) []string {
	var findings []string
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || !isLogCall(call) {
			return true
		}
		pos := fset.Position(call.Pos())
		where := filepath.Base(pos.Filename) + ":" + strconv.Itoa(pos.Line)
		for _, arg := range call.Args {
			if lit, ok := arg.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				for _, marker := range loggedMessageTextFormatMarkers {
					if strings.Contains(lit.Value, marker) {
						findings = append(findings, where+" format contains "+marker)
					}
				}
				continue
			}
			if expr := messageTextOutsideLen(arg); expr != "" {
				findings = append(findings, where+" logs "+expr)
			}
		}
		return true
	})
	return findings
}

// messageTextOutsideLen reports a message-text value used anywhere in expr
// except as the argument of len(...) or inside an ==/!= comparison.
func messageTextOutsideLen(expr ast.Expr) string {
	found := ""
	ast.Inspect(expr, func(n ast.Node) bool {
		if found != "" {
			return false
		}
		switch node := n.(type) {
		case *ast.BinaryExpr:
			// A comparison logs a boolean, not the text.
			if node.Op == token.EQL || node.Op == token.NEQ {
				return false
			}
		case *ast.CallExpr:
			if id, ok := node.Fun.(*ast.Ident); ok && id.Name == "len" {
				return false
			}
		case *ast.SelectorExpr:
			if id, ok := node.X.(*ast.Ident); ok && loggedMessageTextSelectors[id.Name][node.Sel.Name] {
				found = id.Name + "." + node.Sel.Name
				return false
			}
		case *ast.Ident:
			if loggedMessageTextIdents[node.Name] {
				found = node.Name
				return false
			}
		}
		return true
	})
	return found
}
