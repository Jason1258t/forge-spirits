package backend

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"forge.local/backend/demo"
	"forge.local/gateway"
)

func TestSubscriptionPanel(t *testing.T) {
	t.Setenv("FS_EGRESS_FILE", "")
	const path = "/gateways/nvidia"
	standalone(t).do("GET", "/gateways", "", "", nil, 503, "")
	var gets, posts atomic.Int32
	const secret = "fixture-key-private"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			switch gets.Add(1) {
			case 1:
				io.WriteString(w, `{"data":[{"id":"a/model","context_length":4096,"owned_by":"a"},{"id":"b"},{"id":"b"}]}`)
			case 2:
				w.WriteHeader(429)
			case 3:
				io.WriteString(w, `{"data":[{"id":"b"},{"id":"c"}]}`)
			default:
				io.WriteString(w, `{"data":[]}`)
			}
		case "POST /v1/chat/completions":
			posts.Add(1)
			body, _ := io.ReadAll(r.Body)
			if !bytes.Contains(body, []byte(`"max_tokens":16`)) || !bytes.Contains(body, []byte(`"model":"b"`)) {
				t.Error("wrong request")
			}
			io.WriteString(w, `{"choices":[{"message":{"content":"OK"}}]}`)
		default:
			t.Error("unexpected upstream route")
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	db := filepath.Join(t.TempDir(), "library.db")
	newPanel := func() panelClient {
		cfg := baseConfig(t)
		lib, err := gateway.Open(db)
		must(t, err)
		t.Cleanup(func() { lib.Close() })
		cfg.Modules.Library = lib
		d := demo.NewTasks()
		app, err := New(cfg, d, d)
		must(t, err)
		t.Cleanup(func() { app.Close() })
		return panel(t, app)
	}
	p := newPanel()
	body := object{"name": "NVIDIA", "format": gateway.Chat, "baseUrl": srv.URL + "/v1", "enabled": true, "apiKey": secret}
	code, _, err := p.call("reader", origin, "PUT", path, "no", `"0"`, body)
	must(t, err)
	if code != 403 {
		t.Fatal(code)
	}
	p.do("PUT", path, "new", `"0"`, body, 200, "GatewayResult")
	// Discard the first response. A different process must recover the same receipt.
	p = newPanel()
	saved := p.do("PUT", path, "new", `"0"`, body, 200, "GatewayResult")["gateway"].(object)
	if saved["count"] != float64(2) || posts.Load() != 0 || gets.Load() != 1 {
		t.Fatal(saved)
	}
	for path, schema := range map[string]string{"/gateways": "GatewayPage", "/connections": "ConnectionPage", "/model-matrix": "ModelMatrix"} {
		if bytes.Contains(encode(p.get(path, schema)), []byte(secret)) {
			t.Error("secret in response")
		}
	}
	routes := p.get("/routes", "RoutePage")["items"].([]any)
	if len(routes) != 1 || routes[0].(object)["id"] != "nvidia" || routes[0].(object)["minTier"] != "A" {
		t.Fatal(routes)
	}
	var b string
	for _, item := range p.get("/connections", "ConnectionPage")["items"].([]any) {
		x := item.(object)
		if x["model"] == "b" {
			b = field(x, "id")
		} else if x["info"].(object)["contextTokens"] != float64(4096) {
			t.Fatal(x)
		}
	}
	if b == "" {
		t.Fatal("no b")
	}
	for i := 0; i < 2; i++ {
		if i == 1 {
			p = newPanel()
		}
		d := p.post("/connections/"+b+"/diagnose", "single", object{"revision": 1}, 200, "Diagnostic")
		if d["status"] != "success" || posts.Load() != 1 {
			t.Fatal(d, posts.Load())
		}
	}
	p.do("DELETE", "/connections/"+b, "forbid", `"1"`, nil, 412, "")
	for i, detail := range []string{"rate_limited", "listed", "listed"} {
		rec := p.post(path+"/sync", string(rune('a'+i)), object{"revision": 1 + i}, 200, "GatewayResult")
		if rec["detail"] != detail {
			t.Fatal(rec)
		}
		rows := p.get("/model-matrix", "ModelMatrix")["items"].([]any)
		if i == 2 {
			if len(rows) != 0 {
				t.Fatal("empty catalog ignored")
			}
			break
		}
		if len(rows) != 2 {
			t.Fatal(rows)
		}
		found := false
		for _, item := range rows {
			row := item.(object)
			if row["inference"] != nil {
				t.Fatal("diagnosis counted as harness inference")
			}
			if row["model"] == "b" && row["connectionId"] == b && row["diagnostic"] != nil {
				found = true
			}
			if i == 0 && row["status"] != "unavailable" {
				t.Fatal(row)
			}
			if i == 1 && row["model"] == "a/model" {
				t.Fatal("missing model retained")
			}
		}
		if !found {
			t.Fatal(rows)
		}
	}
	p.do("DELETE", path, "remove", `"4"`, nil, 200, "GatewayResult")
	if len(p.get("/routes", "RoutePage")["items"].([]any)) != 0 {
		t.Fatal("orphan route")
	}
	if len(p.get("/gateways", "GatewayPage")["items"].([]any)) != 0 {
		t.Fatal("gateway not deleted")
	}
	data, err := os.ReadFile(db)
	must(t, err)
	keys, err := os.ReadDir(db + ".keys")
	must(t, err)
	if bytes.Contains(data, []byte(secret)) || len(keys) != 0 {
		t.Fatal("secret retained")
	}
}
