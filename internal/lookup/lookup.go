// Package lookup is the HTTP lookup node's service for real calls (design
// D4): pbxd POSTs the call's details as JSON to the node's URL and takes
// the answer's "result" (or a plain-text answer's first line) to choose
// where the call goes.
//
// In an install serving several tenants, a tenant's admin chooses the
// URL, so by default a lookup may not reach the PBX's own networks
// (loopback, private, link-local, the unspecified address): the
// destination is checked at dial time, after DNS, so a name resolving
// inside is refused too. A provider whose lookups are meant to reach a CRM
// inside allows them (AllowPrivate).
package lookup

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"
	"time"

	"github.com/codemodify/comms-pbx/internal/engine"
	"github.com/codemodify/comms-pbx/pbxapi"
	httpclient "goframework.io/networking-http-client"
)

// MaxAnswer bounds an answer's body.
const MaxAnswer = 64 << 10

// ErrPrivate is a lookup refused because its destination is inside.
var ErrPrivate = errors.New("the lookup's address is on a private network")

// HTTP looks calls up over HTTP.
type HTTP struct {
	client *http.Client
}

// New is the lookup service; allowPrivate lets lookups reach private
// networks.
func New(allowPrivate bool) *HTTP {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	if !allowPrivate {
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			ip, err := netip.ParseAddrPort(address)
			if err != nil {
				return err
			}
			if inside(ip.Addr()) {
				return fmt.Errorf("%w: %s", ErrPrivate, ip.Addr())
			}
			return nil
		}
	}
	base := &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: 5 * time.Second, MaxIdleConnsPerHost: 4}
	return &HTTP{client: httpclient.Client(httpclient.Base(base), httpclient.Timeout(30*time.Second))}
}

// special are networks that are not the internet, beyond what netip's
// predicates know: carrier-grade NAT, IETF protocol assignments,
// benchmarking, and IPv6's ways back into IPv4 (NAT64, 6to4).
var special = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2002::/16"),
}

func inside(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	for _, p := range special {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// Question is what a lookup sends.
type Question struct {
	TenantID    string `json:"tenantId"`
	Node        string `json:"node"`
	From        string `json:"from"`
	To          string `json:"to"`
	ExtensionID string `json:"extensionId,omitempty"`
}

// Lookup asks node's URL, within ctx (the node's timeout).
func (thisRef *HTTP) Lookup(ctx context.Context, node pbxapi.Object, call engine.Call) (string, error) {
	question := Question{TenantID: call.TenantID, Node: node.Name, From: call.From, To: call.To}
	if call.Extension != nil {
		question.ExtensionID = call.Extension.ID
	}
	body, _ := json.Marshal(question)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, node.HTTPLookup.URL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/plain")
	request.Header.Set("User-Agent", "comms-pbx")
	for name, value := range node.HTTPLookup.Headers {
		request.Header.Set(name, value)
	}
	data, header, err := httpclient.Do(thisRef.client, request, MaxAnswer)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(header.Get("Content-Type"), "application/json") {
		var answer struct {
			Result *string `json:"result"`
		}
		if err := json.Unmarshal(data, &answer); err != nil {
			return "", fmt.Errorf("the answer is not JSON: %w", err)
		}
		if answer.Result == nil {
			return "", errors.New(`the answer has no "result"`)
		}
		return *answer.Result, nil
	}
	line, _, _ := bufio.NewReader(bytes.NewReader(data)).ReadLine()
	return strings.TrimSpace(string(line)), nil
}
