package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/devices"
)

type fakeLaptopSource struct {
	peers []devices.PeerState
	bus   *devices.Bus
	calls []devices.RemoteToolRequest
	resp  devices.RemoteToolResponse
	err   error
}

func (f *fakeLaptopSource) OnlineInbound() []devices.PeerState { return f.peers }
func (f *fakeLaptopSource) FindByName(name string) (devices.Peer, bool) {
	for _, p := range f.peers {
		if p.Name == name {
			return devices.Peer{ID: p.ID, Name: p.Name}, true
		}
	}
	return devices.Peer{}, false
}
func (f *fakeLaptopSource) Tools(context.Context, devices.Peer) ([]devices.RemoteToolSpec, error) {
	return nil, nil
}
func (f *fakeLaptopSource) CallTool(_ context.Context, _ devices.Peer, req devices.RemoteToolRequest) (devices.RemoteToolResponse, error) {
	f.calls = append(f.calls, req)
	return f.resp, f.err
}
func (f *fakeLaptopSource) Subscribe() (<-chan devices.Event, func()) { return f.bus.Subscribe() }

func TestLaptopToolsBaselineAndOnline(t *testing.T) {
	reg := NewRegistry()
	src := &fakeLaptopSource{bus: devices.NewBus()}
	lt := NewLaptopTools(reg, src, t.TempDir(), "MacBook Pro", true)
	lt.Sync()

	// REQ-MDV-001: with no online laptop, none of the three tools exist.
	for _, name := range LaptopToolNames {
		if _, ok := reg.Get(name); ok {
			t.Fatalf("baseline must not register %s", name)
		}
	}

	// Bring NixOS laptop online.
	src.peers = []devices.PeerState{{ID: "d_1", Name: "NixOS laptop", Status: "online", AllowInbound: true, Features: devices.LocalFeatures()}}
	src.resp = devices.RemoteToolResponse{Output: "built ok"}
	lt.Sync()
	for _, name := range LaptopToolNames {
		if _, ok := reg.Get(name); !ok {
			t.Fatalf("expected %s to be registered when laptop is online", name)
		}
	}

	bashTool, _ := reg.Get("laptop_bash")
	if bashTool.Risk(nil) != core.RiskRemote {
		t.Fatalf("expected RiskRemote, got %s", bashTool.Risk(nil))
	}
	out, err := bashTool.Call(context.Background(), core.ToolCtx{AgentName: "lana", CallID: "c1"}, json.RawMessage(`{"laptop":"NixOS laptop","command":"nix build"}`))
	if err != nil || out.Status != core.ToolStatusSuccess || out.Output != "built ok" {
		t.Fatalf("unexpected result: out=%+v err=%v", out, err)
	}
	if out.Meta["laptop"] != "NixOS laptop" {
		t.Fatalf("expected meta.laptop=NixOS laptop, got %v", out.Meta)
	}

	// Turning use_linked off hides them again.
	lt.SetUseLinked(false)
	for _, name := range LaptopToolNames {
		if _, ok := reg.Get(name); ok {
			t.Fatalf("use_linked=false must unregister %s", name)
		}
	}
}

func TestPeerRunnerRefusesHardline(t *testing.T) {
	reg := NewRegistry()
	_ = reg.Register(NewBash(nil))
	pr := &PeerRunner{
		Registry: reg,
		Home:     t.TempDir(),
		SelfName: "NixOS laptop",
		UserHome: "/home/nadia",
		HardlineCheck: func(tool string, _ json.RawMessage, _, _ string) *core.HardlineMatch {
			if tool == "bash" {
				return &core.HardlineMatch{Rule: "HL-B-001", Tier: core.HardlineBlock, Reason: "recursive delete"}
			}
			return nil
		},
	}
	resp, err := pr.CallTool(context.Background(), "MacBook Pro", devices.RemoteToolRequest{
		Tool:  "bash",
		Input: json.RawMessage(`{"command":"rm -rf /"}`),
	})
	if err != nil {
		t.Fatalf("CallTool error: %v", err)
	}
	if !resp.IsError || resp.Refused == nil {
		t.Fatalf("expected hardline refusal, got %+v", resp)
	}
}
