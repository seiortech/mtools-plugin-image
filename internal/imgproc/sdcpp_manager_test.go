package imgproc

import (
	"context"
	"testing"

	"github.com/seiortech/mtools-sdk/bindiscover"
)

type fakeSDDiscoverer struct {
	gotSpec bindiscover.Spec
	cands   []bindiscover.Candidate
}

func (f *fakeSDDiscoverer) Discover(_ context.Context, spec bindiscover.Spec) []bindiscover.Candidate {
	f.gotSpec = spec
	return f.cands
}

func TestDiscoverSDCLIWith(t *testing.T) {
	fd := &fakeSDDiscoverer{
		cands: []bindiscover.Candidate{
			{Path: "/usr/local/bin/sd-cli", Source: bindiscover.SourceHomebrew, Version: "1.0.0"},
		},
	}
	cands := DiscoverSDCLIWith(context.Background(), fd, "/shared", "/data", "~/bin/sd-cli", true)
	if len(cands) != 1 || cands[0].Version != "1.0.0" {
		t.Fatalf("unexpected sd-cli candidates: %+v", cands)
	}
	if len(fd.gotSpec.Names) != 2 || fd.gotSpec.Names[0] != "sd-cli" || fd.gotSpec.Names[1] != "sd" {
		t.Fatalf("expected Names=[sd-cli sd], got %v", fd.gotSpec.Names)
	}
}
