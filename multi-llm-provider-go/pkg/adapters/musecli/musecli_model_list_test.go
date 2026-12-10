package musecli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A real `muse serve` model/list answer (Muse Code 1.4.28), trimmed, plus a
// model the code catalog does not know yet.
const museModelListFixture = `{"models":[` +
	`{"contextLimit":1007997,"defaultReasoningEffort":"high","displayLabel":"muse-wonder-1.0","isDefault":true,"modelId":"muse-wonder-1.0","outputLimit":128000,"variants":["minimal","low","medium","high","xhigh","max"]},` +
	`{"contextLimit":1007997,"defaultReasoningEffort":"high","displayLabel":"muse-ember-1.1","modelId":"muse-ember-1.1","outputLimit":128000,"variants":["minimal","high","max"]},` +
	`{"contextLimit":1007997,"defaultReasoningEffort":"high","displayLabel":"muse-ember-1.0","modelId":"muse-ember-1.0","outputLimit":128000,"variants":["high"]},` +
	`{"contextLimit":2000000,"defaultReasoningEffort":"max","displayLabel":"muse-nova-2.0","modelId":"muse-nova-2.0","outputLimit":256000,"variants":["high","max"]}` +
	`],"profileId":"p","providerId":"meta","source":"providerCatalog"}`

func TestParseMuseModelListKeepsNewDropsRetired(t *testing.T) {
	models, err := ParseMuseModelList([]byte(museModelListFixture))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range models {
		ids = append(ids, m.ID)
	}
	if got := strings.Join(ids, ","); got != "muse-wonder-1.0,muse-ember-1.1,muse-nova-2.0" {
		t.Fatalf("ids = %s", got)
	}
	if models[1].Name != "Muse Ember 1.1" || models[2].Name != "muse-nova-2.0" || models[2].ContextWindow != 2000000 || models[2].DefaultEffort != "max" || len(models[2].Efforts) != 2 {
		t.Fatalf("models = %+v", models)
	}
	if _, err := ParseMuseModelList([]byte(`{"models":[]}`)); err == nil {
		t.Fatal("empty list must be an error so the catalog fallback applies")
	}
}

// fakeMuse writes a `muse` that answers the MSP handshake from a script.
func fakeMuse(t *testing.T, body string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fake")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "muse")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	old := museModelListBinary
	museModelListBinary = path
	t.Cleanup(func() { museModelListBinary = old })
}

func TestListMuseModelsOverMSP(t *testing.T) {
	fakeMuse(t, `read l
echo '{"jsonrpc":"2.0","method":"session/notice","params":{}}'
echo '{"jsonrpc":"2.0","id":"init","result":{}}'
read l
read l
case "$l" in *model/list*) ;; *) exit 3;; esac
echo '{"jsonrpc":"2.0","id":"models","result":`+museModelListFixture+`}'
read l
`)
	models, raw, err := ListMuseModels(context.Background(), []string{"HOME=" + t.TempDir()}, t.TempDir())
	if err != nil {
		t.Fatalf("err = %v raw=%s", err, raw)
	}
	if len(models) != 3 || models[2].ID != "muse-nova-2.0" {
		t.Fatalf("models = %+v", models)
	}
}

func TestListMuseModelsFailsWhenMuseExits(t *testing.T) {
	fakeMuse(t, "exit 1\n")
	if _, _, err := ListMuseModels(context.Background(), nil, t.TempDir()); err == nil {
		t.Fatal("want error when muse serve exits")
	}
}
