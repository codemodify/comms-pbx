package lookup

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/codemodify/comms-pbx/internal/engine"
	"github.com/codemodify/comms-pbx/pbxapi"
)

func node(url string) pbxapi.Object {
	return pbxapi.Object{Name: "vip", Kind: pbxapi.KindHTTPLookup, HTTPLookup: &pbxapi.HTTPLookup{URL: url, Headers: map[string]string{"Authorization": "Bearer t"}}}
}

func TestLookup(t *testing.T) {
	var asked Question
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer t" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		json.NewDecoder(r.Body).Decode(&asked)
		switch r.URL.Path {
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"result": "vip", "name": "Ann"}`))
		case "/text":
			w.Write([]byte("regular\nignored"))
		case "/nothing":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{}`))
		default:
			http.Error(w, "down", http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	l := New(true) // the test server is on the loopback interface
	call := engine.Call{TenantID: "acme", From: "+15550100", To: "+15550199"}
	if got, err := l.Lookup(context.Background(), node(server.URL+"/json"), call); err != nil || got != "vip" {
		t.Fatalf("json: %q, %v", got, err)
	}
	if asked.From != "+15550100" || asked.Node != "vip" || asked.TenantID != "acme" {
		t.Fatalf("asked %+v", asked)
	}
	if got, err := l.Lookup(context.Background(), node(server.URL+"/text"), call); err != nil || got != "regular" {
		t.Fatalf("text: %q, %v", got, err)
	}
	if _, err := l.Lookup(context.Background(), node(server.URL+"/nothing"), call); err == nil {
		t.Fatal("an answer without a result")
	}
	if _, err := l.Lookup(context.Background(), node(server.URL+"/down"), call); err == nil {
		t.Fatal("a 503 answered")
	}
}

func TestPrivateRefused(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("vip")) }))
	defer server.Close()
	_, err := New(false).Lookup(context.Background(), node(server.URL), engine.Call{})
	if !errors.Is(err, ErrPrivate) {
		t.Fatalf("a loopback lookup: %v, want refused", err)
	}
}
