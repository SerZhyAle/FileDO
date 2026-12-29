package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestQueryPortsOwnListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	data, _, err := queryPorts(context.Background(), []string{"--listen", "--protocol", "tcp", "--port", strconv.Itoa(port)})
	if err != nil {
		t.Fatalf("queryPorts: %v", err)
	}
	items := data["ports"].([]queryPortEntry)
	if len(items) != 1 {
		t.Fatalf("ports = %+v, want one entry", items)
	}
	if items[0].PID != uint32(os.Getpid()) || items[0].Name == "" {
		t.Fatalf("owner = %+v, want PID %d with a name", items[0], os.Getpid())
	}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, key := range []string{`"ports"`, `"protocol"`, `"localPort"`, `"pid"`, `"name"`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("JSON %s has no %s", raw, key)
		}
	}
}

func TestQueryPortsFree(t *testing.T) {
	data, _, err := queryPorts(context.Background(), []string{"--free"})
	if err != nil {
		t.Fatalf("queryPorts --free: %v", err)
	}
	port := data["freePort"].(uint16)
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
	if err != nil {
		t.Fatalf("port %d is not free: %v", port, err)
	}
	ln.Close()
}

func TestQueryAdapters(t *testing.T) {
	data, _, err := queryAdapters(context.Background(), []string{"--all"})
	if err != nil {
		t.Fatalf("queryAdapters: %v", err)
	}
	raw, err := json.Marshal(data)
	if err != nil || !strings.Contains(string(raw), `"adapters"`) {
		t.Fatalf("JSON %s, %v", raw, err)
	}
}

func TestQueryNeighbors(t *testing.T) {
	data, _, err := queryNeighbors(context.Background(), nil)
	if err != nil {
		t.Fatalf("queryNeighbors: %v", err)
	}
	raw, err := json.Marshal(data)
	if err != nil || !strings.Contains(string(raw), `"neighbors"`) {
		t.Fatalf("JSON %s, %v", raw, err)
	}

	none, _, err := queryNeighbors(context.Background(), []string{"192.0.2.254"})
	if err != nil {
		t.Fatalf("queryNeighbors unmatched IP: %v", err)
	}
	noneRaw, err := json.Marshal(none)
	if err != nil || !strings.Contains(string(noneRaw), `"neighbors":[]`) {
		t.Fatalf("unmatched JSON = %s, %v", noneRaw, err)
	}
}

func TestQueryDNSLocalhost(t *testing.T) {
	data, _, err := queryDNS(context.Background(), []string{"localhost", "--type", "a"})
	if err != nil {
		t.Fatalf("queryDNS: %v", err)
	}
	raw, err := json.Marshal(data)
	if err != nil || !strings.Contains(string(raw), "127.0.0.1") {
		t.Fatalf("JSON %s, %v", raw, err)
	}
}

func TestQueryDNSPTRLocalhost(t *testing.T) {
	data, lines, err := queryDNS(context.Background(), []string{"127.0.0.1", "--type", "ptr"})
	if err != nil {
		t.Fatalf("queryDNS ptr: %v", err)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, key := range []string{`"ptr"`, `"primaryPtr"`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("JSON %s has no %s", raw, key)
		}
	}
	foundPrimaryLine := false
	for _, line := range lines {
		if strings.HasPrefix(line, "Primary: ") {
			foundPrimaryLine = true
			break
		}
	}
	if !foundPrimaryLine {
		t.Fatalf("text output %v has no Primary: line", lines)
	}
}

func TestQueryNetInvalidOptions(t *testing.T) {
	cases := map[string]queryCollector{
		"--port 0":             queryPorts,
		"--protocol icmp":      queryPorts,
		"--range 10-20":        queryPorts,
		"--free --listen":      queryPorts,
		"--free --range 20-10": queryPorts,
		"--free=1":             queryPorts,
		"--bogus":              queryAdapters,
		"extra":                queryAdapters,
		"--unknown":            queryNeighbors,
		"not-an-ip":            queryNeighbors,
		"--type a":             queryDNS,
		"host --type soa":      queryDNS,
		"host --timeout 1ms":   queryDNS,
		"host --type ptr":      queryDNS,
		"one two":              queryDNS,
	}
	for line, collect := range cases {
		_, _, err := collect(context.Background(), strings.Fields(line))
		if err == nil || failureExitCode(err) != 10 {
			t.Errorf("%q: err = %v, want exit 10", line, err)
		}
	}
}
