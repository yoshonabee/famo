package desktop

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"famo/internal/server"
)

func TestAgentAPIPairingUsesDesktopPrompt(t *testing.T) {
	prompts := make(chan server.PairingRequest, 1)
	b, err := Start(Config{
		DBPath: filepath.Join(t.TempDir(), "famo.db"), APIAddr: "127.0.0.1:0",
		PairingPrompt: func(r server.PairingRequest) { prompts <- r },
	}, fstest.MapFS{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	post := func(path, body string) (*http.Response, map[string]any) {
		t.Helper()
		response, err := http.Post(b.APIURL()+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(response.Body).Decode(&out)
		return response, out
	}
	response, started := post("/api/agent/pair", `{"client_name":"Codex"}`)
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("pair: %d %v", response.StatusCode, started)
	}
	request := <-prompts
	if request.ClientName != "Codex" {
		t.Fatalf("unexpected prompt: %+v", request)
	}
	if err := b.DecidePairing(request.ID, true); err != nil {
		t.Fatal(err)
	}
	response, claimed := post("/api/agent/pair/"+request.ID, `{"secret":"`+started["secret"].(string)+`"}`)
	if response.StatusCode != 200 || claimed["status"] != "approved" {
		t.Fatalf("claim: %d %v", response.StatusCode, claimed)
	}
	client := &http.Client{Transport: bearerTransport{claimed["token"].(string)}}
	tasks, err := client.Get(b.APIURL() + "/api/tasks")
	if err != nil {
		t.Fatal(err)
	}
	tasks.Body.Close()
	if tasks.StatusCode != 200 {
		t.Fatalf("paired token rejected: %d", tasks.StatusCode)
	}
}
