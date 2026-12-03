package httpclient_test

import (
	"context"
	"testing"

	"github.com/wazp/webdx/internal/httpclient"
	"github.com/wazp/webdx/internal/testutil"
)

func TestFollowChain(t *testing.T) {
	srv := testutil.Server(t)
	c := newClient(t, httpclient.Options{})
	chain := c.Follow(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/redirect/chain")}, 10)
	if len(chain.Hops) != 4 || chain.Redirects() != 3 {
		t.Fatalf("hops=%d redirects=%d", len(chain.Hops), chain.Redirects())
	}
	wantStatus := []int{301, 302, 307, 200}
	for i, h := range chain.Hops {
		if h.Status != wantStatus[i] {
			t.Errorf("hop %d status %d, want %d", i, h.Status, wantStatus[i])
		}
	}
	if got := chain.Hops[1].Next.String(); got != srv.URL+"/redirect/two-b" {
		t.Errorf("relative Location resolved to %s", got)
	}
	if got := chain.Final().URL.String(); got != srv.URL+"/ok?from=chain" {
		t.Errorf("final URL %s", got)
	}
	if chain.Loop || chain.Exceeded {
		t.Error("unexpected loop/exceeded")
	}
}

func TestFollowLoopAndLimit(t *testing.T) {
	srv := testutil.Server(t)
	c := newClient(t, httpclient.Options{})
	loop := c.Follow(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/redirect/loop-a")}, 10)
	if !loop.Loop || len(loop.Hops) != 2 {
		t.Errorf("loop=%v hops=%d", loop.Loop, len(loop.Hops))
	}
	many := c.Follow(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/redirect/many?n=20")}, 5)
	if !many.Exceeded || len(many.Hops) != 6 {
		t.Errorf("exceeded=%v hops=%d", many.Exceeded, len(many.Hops))
	}
	exact := c.Follow(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/redirect/many?n=5")}, 5)
	if exact.Exceeded || exact.Final().Status != 200 {
		t.Errorf("max 5 with 5 redirects should complete: exceeded=%v", exact.Exceeded)
	}
	zero := c.Follow(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/redirect/many?n=1")}, 0)
	if !zero.Exceeded || len(zero.Hops) != 1 {
		t.Errorf("max 0: exceeded=%v hops=%d", zero.Exceeded, len(zero.Hops))
	}
}

func TestFollowPreservesQuery(t *testing.T) {
	srv := testutil.Server(t)
	c := newClient(t, httpclient.Options{})
	chain := c.Follow(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/redirect/query?utm_source=a%20b&x=1&x=2")}, 10)
	if got := chain.Final().URL.RawQuery; got != "utm_source=a%20b&x=1&x=2" {
		t.Errorf("query = %q", got)
	}
}

func TestFollowMissingLocation(t *testing.T) {
	srv := testutil.Server(t)
	c := newClient(t, httpclient.Options{})
	chain := c.Follow(context.Background(), httpclient.Request{URL: mustURL(t, srv.URL+"/redirect/nolocation")}, 10)
	if len(chain.Hops) != 1 || chain.Hops[0].Status != 302 || chain.Hops[0].Next != nil {
		t.Errorf("unexpected chain: %+v", chain.Hops)
	}
}
