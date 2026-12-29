package netdiag

import (
	"context"
	"errors"
	"net"
	"reflect"
	"testing"
	"time"
)

type fakeDNSResolver struct {
	lookupIP          func(ctx context.Context, network, host string) ([]net.IP, error)
	lookupCNAME       func(ctx context.Context, host string) (string, error)
	lookupMX          func(ctx context.Context, name string) ([]*net.MX, error)
	lookupNS          func(ctx context.Context, name string) ([]*net.NS, error)
	lookupTXT         func(ctx context.Context, name string) ([]string, error)
	lookupAddr        func(ctx context.Context, addr string) ([]string, error)
	lookupPrimaryAddr func(ctx context.Context, addr string) (string, error)
}

func (f fakeDNSResolver) LookupIP(ctx context.Context, network, host string) ([]net.IP, error) {
	return f.lookupIP(ctx, network, host)
}
func (f fakeDNSResolver) LookupCNAME(ctx context.Context, host string) (string, error) {
	return f.lookupCNAME(ctx, host)
}
func (f fakeDNSResolver) LookupMX(ctx context.Context, name string) ([]*net.MX, error) {
	return f.lookupMX(ctx, name)
}
func (f fakeDNSResolver) LookupNS(ctx context.Context, name string) ([]*net.NS, error) {
	return f.lookupNS(ctx, name)
}
func (f fakeDNSResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	return f.lookupTXT(ctx, name)
}
func (f fakeDNSResolver) LookupAddr(ctx context.Context, addr string) ([]string, error) {
	return f.lookupAddr(ctx, addr)
}
func (f fakeDNSResolver) LookupPrimaryAddr(ctx context.Context, addr string) (string, error) {
	if f.lookupPrimaryAddr == nil {
		return "", errors.New("primary lookup not configured")
	}
	return f.lookupPrimaryAddr(ctx, addr)
}

func TestLookupDNSValidation(t *testing.T) {
	if _, err := LookupDNS(context.Background(), "   ", DNSOptions{}); err == nil {
		t.Fatal("expected error for empty host")
	}
	if _, err := LookupDNS(context.Background(), "localhost", DNSOptions{RecordType: "srv"}); err == nil {
		t.Fatal("expected error for unsupported record type")
	}
}

func TestLookupDNSAllRecordTypes(t *testing.T) {
	notFound := &net.DNSError{Err: "no such host", Name: "example.test", IsNotFound: true}
	r := fakeDNSResolver{
		lookupIP: func(_ context.Context, network, _ string) ([]net.IP, error) {
			if network == "ip4" {
				return []net.IP{net.ParseIP("192.0.2.2"), net.ParseIP("192.0.2.1"), net.ParseIP("192.0.2.1")}, nil
			}
			return []net.IP{net.ParseIP("2001:db8::2"), net.ParseIP("2001:db8::1")}, nil
		},
		lookupCNAME: func(_ context.Context, _ string) (string, error) {
			return "alias.example.test.", nil
		},
		lookupMX: func(_ context.Context, _ string) ([]*net.MX, error) {
			return []*net.MX{{Host: "mail2.example.test.", Pref: 20}, {Host: "mail1.example.test.", Pref: 10}}, nil
		},
		lookupNS: func(_ context.Context, _ string) ([]*net.NS, error) {
			return []*net.NS{{Host: "ns2.example.test."}, {Host: "ns1.example.test."}}, nil
		},
		lookupTXT: func(_ context.Context, _ string) ([]string, error) {
			return []string{"v=spf1 -all"}, nil
		},
		lookupAddr: func(_ context.Context, _ string) ([]string, error) {
			return []string{"b.example.test.", "a.example.test."}, nil
		},
		lookupPrimaryAddr: func(_ context.Context, _ string) (string, error) {
			return "primary.example.test", nil
		},
	}

	ctx := context.Background()
	res, err := lookupDNSWithResolver(ctx, r, "example.test", DNSOptions{})
	if err != nil {
		t.Fatalf("all lookup failed: %v", err)
	}
	if res.RecordType != "all" {
		t.Errorf("RecordType = %q, want all", res.RecordType)
	}
	if !reflect.DeepEqual(res.A, []string{"192.0.2.1", "192.0.2.2"}) {
		t.Errorf("A = %v", res.A)
	}
	if !reflect.DeepEqual(res.AAAA, []string{"2001:db8::1", "2001:db8::2"}) {
		t.Errorf("AAAA = %v", res.AAAA)
	}
	if res.CNAME != "alias.example.test." {
		t.Errorf("CNAME = %q", res.CNAME)
	}
	if !reflect.DeepEqual(res.MX, []string{"10 mail1.example.test.", "20 mail2.example.test."}) {
		t.Errorf("MX = %v", res.MX)
	}
	if !reflect.DeepEqual(res.NS, []string{"ns1.example.test.", "ns2.example.test."}) {
		t.Errorf("NS = %v", res.NS)
	}
	if !reflect.DeepEqual(res.TXT, []string{"v=spf1 -all"}) {
		t.Errorf("TXT = %v", res.TXT)
	}

	// Single record queries.
	singleChecks := []struct {
		rtype string
		check func(DNSResult) bool
	}{
		{"a", func(x DNSResult) bool { return len(x.A) == 2 }},
		{"aaaa", func(x DNSResult) bool { return len(x.AAAA) == 2 }},
		{"cname", func(x DNSResult) bool { return x.CNAME == "alias.example.test." }},
		{"mx", func(x DNSResult) bool { return len(x.MX) == 2 }},
		{"ns", func(x DNSResult) bool { return len(x.NS) == 2 }},
		{"txt", func(x DNSResult) bool { return len(x.TXT) == 1 }},
		{"ptr", func(x DNSResult) bool {
			return reflect.DeepEqual(x.PTR, []string{"a.example.test.", "b.example.test."}) && x.PrimaryPTR == "primary.example.test"
		}},
	}
	for _, sc := range singleChecks {
		out, err := lookupDNSWithResolver(ctx, r, "example.test", DNSOptions{RecordType: sc.rtype})
		if err != nil || !sc.check(out) {
			t.Errorf("single %s lookup = (%+v, %v)", sc.rtype, out, err)
		}
	}

	// "all" on an IP queries PTR.
	ipRes, err := lookupDNSWithResolver(ctx, r, "192.0.2.1", DNSOptions{})
	if err != nil || !reflect.DeepEqual(ipRes.PTR, []string{"a.example.test.", "b.example.test."}) || ipRes.PrimaryPTR != "primary.example.test" {
		t.Errorf("IP all lookup = (%+v, %v)", ipRes, err)
	}

	// Partial failure + self-CNAME suppressed in "all" mode.
	partial := fakeDNSResolver{
		lookupIP: func(_ context.Context, network, _ string) ([]net.IP, error) {
			if network == "ip4" {
				return []net.IP{net.ParseIP("127.0.0.1")}, nil
			}
			return nil, notFound
		},
		lookupCNAME: func(_ context.Context, host string) (string, error) { return host + ".", nil },
		lookupMX:    func(_ context.Context, _ string) ([]*net.MX, error) { return nil, notFound },
		lookupNS:    func(_ context.Context, _ string) ([]*net.NS, error) { return nil, notFound },
		lookupTXT:   func(_ context.Context, _ string) ([]string, error) { return nil, notFound },
		lookupAddr:  func(_ context.Context, _ string) ([]string, error) { return nil, notFound },
	}
	pRes, err := lookupDNSWithResolver(ctx, partial, "example.test", DNSOptions{})
	if err != nil {
		t.Fatalf("partial all lookup should succeed, got %v", err)
	}
	if pRes.CNAME != "" {
		t.Errorf("expected self-CNAME to be omitted in all mode, got %q", pRes.CNAME)
	}

	// Total failure returns the first error and populates Error and ElapsedMs.
	failAll := fakeDNSResolver{
		lookupIP:    func(_ context.Context, _, _ string) ([]net.IP, error) { return nil, notFound },
		lookupCNAME: func(_ context.Context, _ string) (string, error) { return "", notFound },
		lookupMX:    func(_ context.Context, _ string) ([]*net.MX, error) { return nil, notFound },
		lookupNS:    func(_ context.Context, _ string) ([]*net.NS, error) { return nil, notFound },
		lookupTXT:   func(_ context.Context, _ string) ([]string, error) { return nil, notFound },
		lookupAddr:  func(_ context.Context, _ string) ([]string, error) { return nil, notFound },
	}
	fRes, err := lookupDNSWithResolver(ctx, failAll, "missing.example.test", DNSOptions{})
	if !errors.Is(err, notFound) || fRes.Error == "" {
		t.Fatalf("expected notFound error and populated Error field, got (%+v, %v)", fRes, err)
	}
}

func TestLookupDNSTimeout(t *testing.T) {
	slow := fakeDNSResolver{
		lookupIP: func(ctx context.Context, _, _ string) ([]net.IP, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	res, err := lookupDNSWithResolver(context.Background(), slow, "slow.example.test", DNSOptions{
		RecordType: "a",
		Timeout:    50 * time.Millisecond,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	if res.Error == "" || res.ElapsedMs < 30 {
		t.Fatalf("unexpected timeout result: %+v", res)
	}
}

func TestLookupDNSLocalhostReal(t *testing.T) {
	res, err := LookupDNS(context.Background(), "localhost", DNSOptions{
		RecordType: "a",
		Timeout:    2 * time.Second,
	})
	if err != nil {
		t.Fatalf("LookupDNS(localhost, a): %v", err)
	}
	if !reflect.DeepEqual(res.A, []string{"127.0.0.1"}) {
		t.Fatalf("LookupDNS(localhost, a) = %+v, want [127.0.0.1]", res.A)
	}
	if res.ElapsedMs < 0 {
		t.Fatalf("negative ElapsedMs: %d", res.ElapsedMs)
	}
}

func TestLookupDNSPrimaryPTRFallback(t *testing.T) {
	notFound := &net.DNSError{Err: "no such host", Name: "192.0.2.1", IsNotFound: true}
	ctx := context.Background()

	// PTR succeeds, primary fails -> PTR returned, PrimaryPTR empty, no error.
	onlyPTR := fakeDNSResolver{
		lookupAddr:        func(context.Context, string) ([]string, error) { return []string{"b.test.", "a.test."}, nil },
		lookupPrimaryAddr: func(context.Context, string) (string, error) { return "", notFound },
	}
	res, err := lookupDNSWithResolver(ctx, onlyPTR, "192.0.2.1", DNSOptions{RecordType: "ptr"})
	if err != nil || !reflect.DeepEqual(res.PTR, []string{"a.test.", "b.test."}) || res.PrimaryPTR != "" {
		t.Fatalf("onlyPTR = (%+v, %v)", res, err)
	}

	// PTR fails, primary succeeds -> PrimaryPTR returned, PTR empty, no error.
	onlyPrimary := fakeDNSResolver{
		lookupAddr:        func(context.Context, string) ([]string, error) { return nil, notFound },
		lookupPrimaryAddr: func(context.Context, string) (string, error) { return "box.local", nil },
	}
	res, err = lookupDNSWithResolver(ctx, onlyPrimary, "192.0.2.1", DNSOptions{RecordType: "ptr"})
	if err != nil || len(res.PTR) != 0 || res.PrimaryPTR != "box.local" {
		t.Fatalf("onlyPrimary = (%+v, %v)", res, err)
	}

	// Both fail -> returns error.
	bothFail := fakeDNSResolver{
		lookupAddr:        func(context.Context, string) ([]string, error) { return nil, notFound },
		lookupPrimaryAddr: func(context.Context, string) (string, error) { return "", notFound },
	}
	res, err = lookupDNSWithResolver(ctx, bothFail, "192.0.2.1", DNSOptions{RecordType: "ptr"})
	if !errors.Is(err, notFound) || res.Error == "" {
		t.Fatalf("bothFail = (%+v, %v), want notFound", res, err)
	}
}

func TestLookupDNSLocalhostPTRReal(t *testing.T) {
	ctx := context.Background()
	for _, ip := range []string{"127.0.0.1", "::1"} {
		wantPrimary, err := lookupPrimaryAddrWindows(ctx, ip)
		if err != nil {
			t.Fatalf("lookupPrimaryAddrWindows(%s): %v", ip, err)
		}
		res, err := LookupDNS(ctx, ip, DNSOptions{
			RecordType: "ptr",
			Timeout:    2 * time.Second,
		})
		if err != nil {
			t.Fatalf("LookupDNS(%s, ptr): %v", ip, err)
		}
		if res.PrimaryPTR == "" || res.PrimaryPTR != wantPrimary {
			t.Fatalf("LookupDNS(%s, ptr) PrimaryPTR = %q, want %q", ip, res.PrimaryPTR, wantPrimary)
		}
		if len(res.PTR) == 0 {
			t.Fatalf("LookupDNS(%s, ptr) PTR is empty", ip)
		}
	}
}

// A name of the local network has addresses and no answer for the rest: that is
// no failure, and it does not take the full time (FILEDO-1374).
func TestLookupDNSAllWithoutAnswerForTheRest(t *testing.T) {
	silent := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	r := fakeDNSResolver{
		lookupIP: func(_ context.Context, network, _ string) ([]net.IP, error) {
			if network == "ip4" {
				return []net.IP{net.ParseIP("192.0.2.1")}, nil
			}
			return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
		},
		lookupCNAME: func(context.Context, string) (string, error) { return "", nil },
		lookupMX:    func(ctx context.Context, _ string) ([]*net.MX, error) { return nil, silent(ctx) },
		lookupNS:    func(ctx context.Context, _ string) ([]*net.NS, error) { return nil, silent(ctx) },
		lookupTXT: func(context.Context, string) ([]string, error) {
			return nil, &net.DNSError{Err: "timeout", IsTimeout: true}
		},
		lookupAddr: func(context.Context, string) ([]string, error) { return []string{"b.", "a.", "b."}, nil },
	}
	for _, timeout := range []time.Duration{50 * time.Millisecond, time.Hour} {
		if timeout > time.Minute && testing.Short() {
			continue
		}
		res, err := lookupDNSWithResolver(context.Background(), r, "box", DNSOptions{Timeout: timeout})
		if err != nil || res.Error != "" || !reflect.DeepEqual(res.A, []string{"192.0.2.1"}) || !reflect.DeepEqual(res.Unanswered, []string{"mx", "ns", "txt"}) {
			t.Fatalf("timeout %v: %+v, %v", timeout, res, err)
		}
	}
	res, err := lookupDNSWithResolver(context.Background(), r, "127.0.0.1", DNSOptions{})
	if err != nil || !reflect.DeepEqual(res.PTR, []string{"a.", "b."}) {
		t.Fatalf("repeated names: %+v, %v", res, err)
	}
	r.lookupIP = func(ctx context.Context, _, _ string) ([]net.IP, error) { return nil, silent(ctx) }
	if _, err := lookupDNSWithResolver(context.Background(), r, "box", DNSOptions{Timeout: 50 * time.Millisecond}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("nothing answered: %v", err)
	}
}
