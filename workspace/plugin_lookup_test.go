package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/manishiitg/coding-agent-loop/workspace/pluginbundle"
	"github.com/spf13/viper"
)

// Run the actual discovery handler twice against the same private index.
// Only response size and document counts are deterministic; time is evidence,
// not an assertion on a shared builder.
func TestPluginLookupScale(t *testing.T) {
	docs := t.TempDir()
	old := viper.GetString("docs-dir")
	viper.Set("docs-dir", docs)
	t.Cleanup(func() { viper.Set("docs-dir", old) })
	router := gin.New()
	router.POST("/list", handleWorkspaceSkillList)
	for _, size := range []int{0, 50, 500} {
		root := fmt.Sprintf("Crew/lookup-%d", size)
		dir := filepath.Join(docs, root, ".plugin-packages")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		idx := pluginIndex{}
		for i := 0; i < size; i++ {
			alias := fmt.Sprintf("guide-%d", i)
			guide := []byte(fmt.Sprintf("---\nname: %s\ndescription: example\n---\n%s", alias, bytes.Repeat([]byte("x"), 2048)))
			hash := fmt.Sprintf("%x", sha256.Sum256(guide))
			if err := os.WriteFile(filepath.Join(dir, hash), guide, 0600); err != nil {
				t.Fatal(err)
			}
			idx[hash] = pluginRecord{Current: pluginbundle.Release{ID: hash, Digest: hash, Skills: []pluginbundle.Skill{{Name: alias, Alias: alias, GuideHash: hash}}}}
		}
		raw, _ := json.Marshal(idx)
		if err := os.WriteFile(filepath.Join(dir, "index.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		lookup := func(name string, want int) int {
			body, _ := json.Marshal(workspaceSkillRequest{WorkspacePath: root, Name: name})
			w := httptest.NewRecorder()
			start := time.Now()
			router.ServeHTTP(w, httptest.NewRequest("POST", "/list", bytes.NewReader(body)))
			elapsed := time.Since(start)
			var result struct{ Documents []workspaceSkillDocument }
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Documents) != want || name != "" && want == 1 && result.Documents[0].Name != name {
				t.Fatalf("size=%d status=%d returned=%d", size, w.Code, len(result.Documents))
			}
			t.Logf("VERIFY-METRIC: installed=%d targeted=%t returned=%d response_bytes=%d elapsed_us=%d", size, name != "", want, w.Body.Len(), elapsed.Microseconds())
			return w.Body.Len()
		}
		full := lookup("", size)
		one := lookup("guide-0", min(1, size))
		if size > 1 && one*10 >= full {
			t.Fatal("unrelated guide bytes returned")
		}
	}
}
