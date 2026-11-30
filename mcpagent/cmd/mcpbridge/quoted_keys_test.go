package main

import (
	"encoding/json"
	"testing"
)

// Antigravity sends dashboard's files map with its JSON quotes kept in the key; the tool must see index.html.
func TestUnquoteArgumentKeysRepairsQuotedMapKeys(t *testing.T) {
	var args map[string]any
	raw := `{"action":"create","files":{"\"index.html\"":"<!doctype html>","\"scripts/a.py\"":"x","plain.css":"y"},"list":[{"\"k\"":1}],"keep":{"\"a\"":1,"a":2},"value":"\"quoted value\""}`
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		t.Fatal(err)
	}
	unquoteArgumentKeys(args)
	files := args["files"].(map[string]any)
	if files["index.html"] != "<!doctype html>" || files["scripts/a.py"] != "x" || files["plain.css"] != "y" || len(files) != 3 {
		t.Fatalf("files = %v", files)
	}
	if args["list"].([]any)[0].(map[string]any)["k"] != float64(1) {
		t.Fatalf("list = %v", args["list"])
	}
	if keep := args["keep"].(map[string]any); keep["a"] != float64(2) || keep[`"a"`] != float64(1) {
		t.Fatalf("a plain key that is present was overwritten: %v", keep)
	}
	if args["value"] != `"quoted value"` {
		t.Fatalf("a value was changed: %v", args["value"])
	}
}
