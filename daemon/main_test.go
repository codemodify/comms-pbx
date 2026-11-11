package main

import (
	"slices"
	"testing"
)

// The clients' origins are the configuration's and the web UI's, made from
// its address and names as pbx-wui makes its own (R38); the web UI needs a
// WebSocket listener to pass its page's connection on to; "web", which
// pbx-wui replaced, is refused, saying so.
func TestTheOriginsAreTheWebUIs(t *testing.T) {
	ws := []string{"unix:///run/comms-pbx/pbxd.sock", "ws://127.0.0.1:7444/clients"}
	got, err := clientOrigins(&Config{Listen: ws, Origins: []string{"https://softphone.example.com"},
		WUI: &WUI{Listen: "127.0.0.1:7480", Hosts: []string{"pbx.example.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"https://softphone.example.com", "http://127.0.0.1:7480", "http://localhost:7480", "https://pbx.example.com"} {
		if !slices.Contains(got, want) {
			t.Errorf("%q not in %q", want, got)
		}
	}
	if slices.Contains(got, "http://evil.example:7480") {
		t.Errorf("another name in %q", got)
	}
	if got, err := clientOrigins(&Config{Listen: ws[:1], Origins: []string{"https://softphone.example.com"}}); err != nil || !slices.Equal(got, []string{"https://softphone.example.com"}) {
		t.Errorf("no web UI: %q, %v", got, err)
	}
	for name, config := range map[string]Config{
		"a name that is not a Host value": {Listen: ws, WUI: &WUI{Listen: "127.0.0.1:7480", Hosts: []string{"https://pbx.example.com"}}},
		"no WebSocket listener":           {Listen: ws[:1], WUI: &WUI{Listen: "127.0.0.1:7480"}},
		"the old web":                     {Listen: ws, Web: &Web{Listen: "127.0.0.1:7480"}},
	} {
		if _, err := clientOrigins(&config); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// pbxd takes pbx-wui's word on where each browser is (R47): from the
// loopback interface when there is a web UI, from the proxies configured
// when they are, from no one without either or with none listed.
func TestTheWebUIIsTrusted(t *testing.T) {
	for _, test := range []struct {
		config Config
		want   []string
	}{
		{Config{WUI: &WUI{Listen: "127.0.0.1:7480"}}, []string{"loopback"}},
		{Config{WUI: &WUI{Listen: ":443"}, Proxies: []string{"192.0.2.10"}}, []string{"192.0.2.10"}},
		{Config{Proxies: []string{"loopback"}}, []string{"loopback"}},
		{Config{WUI: &WUI{Listen: "127.0.0.1:7480"}, Proxies: []string{}}, []string{}},
		{Config{}, nil},
	} {
		if got := clientProxies(&test.config).Trusted; !slices.Equal(got, test.want) {
			t.Errorf("%+v: %q, want %q", test.config, got, test.want)
		}
	}
}
