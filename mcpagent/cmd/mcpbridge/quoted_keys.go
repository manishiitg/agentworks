package main

import "strings"

// unquoteArgumentKeys repairs object keys a model wrote with their JSON quotes kept: Antigravity (Gemini) sends a
// nested map such as dashboard's files as {"\"index.html\"": "..."}, and the tool then sees a path with quotes in
// it. A key wrapped in literal double quotes is unwrapped, at any depth, unless the plain key is also present.
// Values are left as they are.
func unquoteArgumentKeys(v any) any {
	switch val := v.(type) {
	case map[string]any:
		for k, item := range val {
			val[k] = unquoteArgumentKeys(item)
		}
		for k, item := range val {
			if len(k) < 3 || !strings.HasPrefix(k, `"`) || !strings.HasSuffix(k, `"`) {
				continue
			}
			plain := k[1 : len(k)-1]
			if strings.Contains(plain, `"`) {
				continue
			}
			if _, taken := val[plain]; taken {
				continue
			}
			delete(val, k)
			val[plain] = item
		}
		return val
	case []any:
		for i, item := range val {
			val[i] = unquoteArgumentKeys(item)
		}
		return val
	}
	return v
}
