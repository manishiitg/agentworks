package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/manishiitg/coding-agent-loop/workspace/crewroot"
)

type offlineCopyLockFixture struct {
	server     *httptest.Server
	ownerToken string
	agentID    string
	team       crewTeam
	binding    crewOfflineBinding
	chunkRoute string
}

func newOfflineCopyLockFixture(t *testing.T) *offlineCopyLockFixture {
	t.Helper()
	env := newTriggerLinkEnv(t)
	t.Setenv("AUTH_SECRET", "offline-copy-lock-test-secret")
	t.Setenv("AGENTWORKS_DEPLOYMENT_MODE", "server")
	t.Setenv("AGENTWORKS_ENABLED_PRODUCT_SURFACES", "agentworks,work,bullpen")

	const agentID = "team-agent-11111111-2222-4333-8444-555555555555"
	row := crewTeamRegisteredAgent{ID: agentID, OwnerID: "owner", Tab: "source", ChatKey: "alpha:chat:source", InTeam: true, Place: "mac"}
	team := crewTeam{
		ProjectID: "alpha",
		OwnerID:   "owner",
		On:        true,
		People:    []crewTeamPerson{{UserID: "other"}},
		Agents:    map[string]crewTeamRegisteredAgent{agentID: row},
	}
	if err := writeCrewTeamAgentFixture(team); err != nil {
		t.Fatal(err)
	}
	if err := crewroot.WriteSync("alpha", crewroot.SyncBinding{Mode: "relay", Side: "server", Editing: "local", PairID: "current-pair", PeerProjectID: "local-alpha"}); err != nil {
		t.Fatal(err)
	}
	router := mux.NewRouter()
	env.api.registerCrewTeamRoutes(router.PathPrefix("/api").Subrouter())
	srv := httptest.NewServer(AuthMiddleware(router))
	t.Cleanup(srv.Close)

	ownerToken, err := GenerateJWT("owner", "owner", "")
	if err != nil {
		t.Fatal(err)
	}
	binding := crewOfflineBinding{Provider: "agentworks", Session: "product-session-lock", Attachment: "conversation-lock"}
	query := fmt.Sprintf("?provider=%s&session=%s&attachment=%s", binding.Provider, binding.Session, binding.Attachment)
	return &offlineCopyLockFixture{
		server:     srv,
		ownerToken: ownerToken,
		agentID:    agentID,
		team:       team,
		binding:    binding,
		chunkRoute: fmt.Sprintf("/api/crew-teams/alpha/agents/%s/offline-copy/chunks%s", agentID, query),
	}
}

func (f *offlineCopyLockFixture) do(ctx context.Context, method, path string, body io.Reader) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, f.server.URL+path, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+f.ownerToken)
	req.Header.Set(crewMacPairHeader, "current-pair")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, err
}

func buildChunkFramesForTest(t *testing.T, text string) ([]byte, chunkedFile) {
	t.Helper()
	var frames bytes.Buffer
	v, err := chunkReader(strings.NewReader(text), int64(len(text)), false, func(id string, data []byte) error {
		return writeChunkFrame(&frames, id, data)
	})
	if err != nil {
		t.Fatal(err)
	}
	return frames.Bytes(), v
}

func runPausedOfflineChunkUpload(t *testing.T, f *offlineCopyLockFixture, frameBytes []byte, whilePaused func()) (int, []byte) {
	t.Helper()
	paused := make(chan struct{})
	release := make(chan struct{})
	var closeOnce sync.Once
	releaseUpload := func() { closeOnce.Do(func() { close(release) }) }
	prevHook := crewOfflineChunksBeforeReadForTest
	crewOfflineChunksBeforeReadForTest = func() {
		close(paused)
		<-release
	}
	defer func() {
		releaseUpload()
		crewOfflineChunksBeforeReadForTest = prevHook
	}()

	type putResult struct {
		code int
		body []byte
		err  error
	}
	done := make(chan putResult, 1)
	go func() {
		code, body, err := f.do(t.Context(), http.MethodPut, f.chunkRoute, bytes.NewReader(frameBytes))
		done <- putResult{code: code, body: body, err: err}
	}()

	select {
	case <-paused:
	case res := <-done:
		t.Fatalf("PUT chunks exited before unlocked body read: code=%d err=%v body=%s", res.code, res.err, res.body)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for PUT chunks to reach unlocked body read")
	}

	whilePaused()
	releaseUpload()

	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("PUT chunks transport err: %v", res.err)
		}
		return res.code, res.body
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for PUT chunks to finish after release")
		return 0, nil
	}
}

func TestCrewOfflineCopyStalledChunksDoesNotBlockSameTeamReads(t *testing.T) {
	f := newOfflineCopyLockFixture(t)
	frameBytes, v := buildChunkFramesForTest(t, `{"type":"user","text":"stalled upload body"}`+"\n")

	code, body := runPausedOfflineChunkUpload(t, f, frameBytes, func() {
		reqCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()

		statusBody, _ := json.Marshal(map[string]any{
			"provider":   f.binding.Provider,
			"session":    f.binding.Session,
			"attachment": f.binding.Attachment,
			"source_tab": "source",
		})
		sc, raw, err := f.do(reqCtx, http.MethodPost, "/api/crew-teams/alpha/offline-copy-status", bytes.NewReader(statusBody))
		if err != nil || sc != http.StatusOK || !strings.Contains(string(raw), `"wanted":true`) {
			t.Fatalf("offline-copy-status blocked or failed during stalled PUT chunks: code=%d err=%v body=%s", sc, err, raw)
		}

		sc, raw, err = f.do(reqCtx, http.MethodGet, "/api/crew-teams/alpha/agent-forks", nil)
		if err != nil || sc != http.StatusOK {
			t.Fatalf("agent-forks blocked or failed during stalled PUT chunks: code=%d err=%v body=%s", sc, err, raw)
		}
	})

	if code != http.StatusOK {
		t.Fatalf("stalled PUT chunks failed after release: code=%d body=%s", code, body)
	}
	dir, err := crewOfflineDirectory("alpha", f.agentID)
	if err != nil {
		t.Fatal(err)
	}
	if !hasChunk(filepath.Join(dir, "chunks"), v.Chunks[0]) {
		t.Fatalf("expected stored chunk %s after valid upload", v.Chunks[0].ID)
	}
}

func TestCrewOfflineCopyMidUploadRevocationDeletionReplacementAndResetFailClosed(t *testing.T) {
	t.Run("revoked_unshared_does_not_recreate_dir", func(t *testing.T) {
		f := newOfflineCopyLockFixture(t)
		frameBytes, _ := buildChunkFramesForTest(t, `{"type":"user","text":"revoked mid upload"}`+"\n")
		offlineDir, err := crewOfflineDirectory("alpha", f.agentID)
		if err != nil {
			t.Fatal(err)
		}

		code, body := runPausedOfflineChunkUpload(t, f, frameBytes, func() {
			revoked := f.team
			row := f.team.Agents[f.agentID]
			row.InTeam = false
			revoked.Agents = map[string]crewTeamRegisteredAgent{f.agentID: row}
			if err := writeCrewTeamAgentFixture(revoked); err != nil {
				t.Fatal(err)
			}
			_ = os.RemoveAll(offlineDir)
		})
		if code != http.StatusForbidden {
			t.Fatalf("revoked mid-upload status = %d body=%s, want 403", code, body)
		}
		if _, err := os.Stat(offlineDir); !os.IsNotExist(err) {
			t.Fatalf("revoked mid-upload recreated offline-copy dir %s (err=%v)", offlineDir, err)
		}
	})

	t.Run("agent_deleted_does_not_recreate_dir", func(t *testing.T) {
		f := newOfflineCopyLockFixture(t)
		frameBytes, _ := buildChunkFramesForTest(t, `{"type":"user","text":"deleted mid upload"}`+"\n")
		offlineDir, err := crewOfflineDirectory("alpha", f.agentID)
		if err != nil {
			t.Fatal(err)
		}

		code, body := runPausedOfflineChunkUpload(t, f, frameBytes, func() {
			deleted := f.team
			deleted.Agents = map[string]crewTeamRegisteredAgent{}
			if err := writeCrewTeamAgentFixture(deleted); err != nil {
				t.Fatal(err)
			}
			_ = os.RemoveAll(offlineDir)
		})
		if code != http.StatusForbidden {
			t.Fatalf("deleted mid-upload status = %d body=%s, want 403", code, body)
		}
		if _, err := os.Stat(offlineDir); !os.IsNotExist(err) {
			t.Fatalf("deleted mid-upload recreated offline-copy dir %s (err=%v)", offlineDir, err)
		}
	})

	t.Run("source_replaced_fails_closed", func(t *testing.T) {
		f := newOfflineCopyLockFixture(t)
		frameBytes, _ := buildChunkFramesForTest(t, `{"type":"user","text":"source replaced mid upload"}`+"\n")
		offlineDir, err := crewOfflineDirectory("alpha", f.agentID)
		if err != nil {
			t.Fatal(err)
		}

		code, body := runPausedOfflineChunkUpload(t, f, frameBytes, func() {
			replaced := f.team
			row := f.team.Agents[f.agentID]
			row.Tab = "new-tab"
			row.ChatKey = "alpha:chat:new-tab"
			replaced.Agents = map[string]crewTeamRegisteredAgent{f.agentID: row}
			if err := writeCrewTeamAgentFixture(replaced); err != nil {
				t.Fatal(err)
			}
			_ = os.RemoveAll(offlineDir)
		})
		if code != http.StatusForbidden {
			t.Fatalf("source replaced mid-upload status = %d body=%s, want 403", code, body)
		}
		if _, err := os.Stat(offlineDir); !os.IsNotExist(err) {
			t.Fatalf("source replaced mid-upload recreated offline-copy dir %s (err=%v)", offlineDir, err)
		}
	})

	t.Run("cursor_reset_rewind_rejects_stale_chunks", func(t *testing.T) {
		f := newOfflineCopyLockFixture(t)
		// Commit revision 1 so history.json exists at Revision=1.
		rev1Text := `{"type":"user","text":"revision 1"}` + "\n"
		rev1Frames, rev1File := buildChunkFramesForTest(t, rev1Text)
		if code, raw, err := f.do(t.Context(), http.MethodPut, f.chunkRoute, bytes.NewReader(rev1Frames)); err != nil || code != http.StatusOK {
			t.Fatalf("rev1 chunks failed: code=%d err=%v body=%s", code, err, raw)
		}
		commitRoute := fmt.Sprintf("/api/crew-teams/alpha/agents/%s/offline-copy/commit", f.agentID)
		delta1 := crewOfflineDelta{
			crewOfflineBinding: f.binding,
			BaseRevision:       0,
			Offset:             0,
			PreviousTailHash:   crewOfflineEmptyHash(),
			Delta:              rev1File,
			SourceSize:         rev1File.Size,
		}
		commitBody, _ := json.Marshal(delta1)
		if code, raw, err := f.do(t.Context(), http.MethodPost, commitRoute, bytes.NewReader(commitBody)); err != nil || code != http.StatusOK {
			t.Fatalf("rev1 commit failed: code=%d err=%v body=%s", code, err, raw)
		}

		// Start uploading revision 2 chunks, then reset/rewind mid-upload.
		rev2Frames, rev2File := buildChunkFramesForTest(t, `{"type":"user","text":"stale revision 2 after rewind"}`+"\n")
		offlineDir, err := crewOfflineDirectory("alpha", f.agentID)
		if err != nil {
			t.Fatal(err)
		}
		teamDir, err := crewTeamDir("alpha")
		if err != nil {
			t.Fatal(err)
		}

		code, body := runPausedOfflineChunkUpload(t, f, rev2Frames, func() {
			mu := crewTeamRecordMutex(teamDir)
			mu.Lock()
			defer mu.Unlock()
			if err := resetCrewOfflineCopy("alpha", f.agentID, offlineDir, f.binding); err != nil {
				t.Fatal(err)
			}
		})
		if code != http.StatusConflict {
			t.Fatalf("reset mid-upload status = %d body=%s, want 409", code, body)
		}
		if hasChunk(filepath.Join(offlineDir, "chunks"), rev2File.Chunks[0]) {
			t.Fatalf("stale chunk %s was written after mid-upload reset", rev2File.Chunks[0].ID)
		}
	})
}
