package main

import (
	"bufio"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmc/apple/dispatch"
	vz "github.com/tmc/apple/virtualization"
	controlx "github.com/tmc/cove/internal/control"
	"github.com/tmc/cove/internal/vmrun"
	"github.com/tmc/cove/proto/controlpb"
)

// payloadKey is where each action-bearing command carries its action
// on the wire.
var payloadKey = map[string]string{
	"disk":         "data",
	"pit":          "data",
	"usb":          "data",
	"port-forward": "portForward",
	"operations":   "operations",
	"snapshot":     "snapshot",
	"memory":       "memory",
}

type controlCase struct {
	typ, action string
	line        []byte
}

// controlCases returns one wire request for every (type, action) in
// controlRules, parsed the way ServeConnection parses it.
func controlCases(t *testing.T) []controlCase {
	t.Helper()
	var cases []controlCase
	for typ, rule := range controlRules {
		if rule.actions == nil {
			line, _ := json.Marshal(map[string]any{"type": typ})
			cases = append(cases, controlCase{typ: typ, line: line})
			continue
		}
		key, ok := payloadKey[typ]
		if !ok {
			t.Fatalf("no payload key for action command %q", typ)
		}
		for action := range rule.actions {
			line, _ := json.Marshal(map[string]any{
				"type": typ,
				key:    map[string]any{"action": action, "name": "n"},
			})
			cases = append(cases, controlCase{typ: typ, action: action, line: line})
		}
	}
	sort.Slice(cases, func(i, j int) bool {
		return cases[i].typ+" "+cases[i].action < cases[j].typ+" "+cases[j].action
	})
	return cases
}

func parseControlLine(t *testing.T, line []byte) *controlpb.ControlRequest {
	t.Helper()
	var req controlpb.ControlRequest
	if err := controlx.ProtoJSONUnmarshaler.Unmarshal(line, &req); err != nil {
		t.Fatalf("unmarshal %s: %v", line, err)
	}
	controlx.PopulateLegacyRequestPayloads(string(line), &req)
	return &req
}

func hardenedControlServer() *ControlServer {
	s := &ControlServer{}
	s.SetRunContext(vmrun.RunConfig{}, vmrun.HostConfig{VMDir: "/nonexistent", SandboxLevel: "minimal", Hardened: true})
	return s
}

// wantDenied lists every (type, action) a hardened or sandboxed run
// refuses at runtime. It is written out so that a change to the rules
// table shows up as a change here.
var wantDenied = map[string]bool{
	"disk swap":                      true,
	"disk resize":                    true,
	"pit save":                       true,
	"pit swap":                       true,
	"usb attach-mass-storage":        true,
	"usb attach-passthrough":         true,
	"port-forward start":             true,
	"port-forward start-udp":         true,
	"port-forward start-reverse":     true,
	"port-forward start-reverse-udp": true,
	"iterm2-proxy-start":             true,
	"shared-folders-apply":           true,
	"shared-folders-apply-native":    true,
	"snapshot save":                  true,
	"snapshot restore":               true,
	"snapshot delete":                true,
	"agent-upgrade-stage":            true,
	"agent-mount-volumes":            true,
}

func TestControlAdmissionHardened(t *testing.T) {
	s := hardenedControlServer()
	for _, c := range controlCases(t) {
		name := strings.TrimSpace(c.typ + " " + c.action)
		t.Run(name, func(t *testing.T) {
			req := parseControlLine(t, c.line)
			if got := describeControl(req, c.line); got != name {
				t.Fatalf("describeControl() = %q, want %q (action did not reach the classifier)", got, name)
			}
			resp := s.controlPolicy().admit(req, c.line)
			if !wantDenied[name] {
				if resp != nil {
					t.Fatalf("admit() = %q, want allowed", resp.Error)
				}
				return
			}
			if resp == nil || !strings.Contains(resp.Error, "not permitted under -hardened") {
				t.Fatalf("admit() = %v, want denial", resp)
			}
			// Each dispatch door must refuse it on its own.
			if resp, ok := s.HandleRaw(req, c.line); !ok || !strings.Contains(resp.GetError(), "not permitted") {
				t.Errorf("HandleRaw() = %v, %v; want denial", resp, ok)
			}
			if resp := s.handleRequest(req); !strings.Contains(resp.GetError(), "not permitted") {
				t.Errorf("handleRequest() = %v; want denial", resp)
			}
			if got := handleStreamLine(t, s, req, c.line); !strings.Contains(got.GetError(), "not permitted") {
				t.Errorf("HandleStream() = %v; want denial", got)
			}
			if got := serveControlLine(t, s, c.line); !strings.Contains(got.GetError(), "not permitted") {
				t.Errorf("ServeConnection() = %v; want denial", got)
			}
		})
	}
	for name := range wantDenied {
		found := false
		for _, c := range controlCases(t) {
			if strings.TrimSpace(c.typ+" "+c.action) == name {
				found = true
			}
		}
		if !found {
			t.Errorf("wantDenied lists %q, which controlRules does not", name)
		}
	}
}

func TestControlAdmissionUnknown(t *testing.T) {
	hardened := hardenedControlServer()
	sandboxed := &ControlServer{}
	sandboxed.SetRunContext(vmrun.RunConfig{}, vmrun.HostConfig{VMDir: "/nonexistent", SandboxLevel: "strict"})
	open := &ControlServer{}
	open.SetRunContext(vmrun.RunConfig{}, vmrun.HostConfig{VMDir: "/nonexistent", SandboxLevel: "default"})

	for _, line := range []string{
		`{"type":"bogus"}`,
		`{"type":"usb","data":{"action":"attach-host-usb"}}`,   // alias of attach-passthrough
		`{"type":"usb","data":{"action":"attach-storage"}}`,    // alias of attach-mass-storage
		`{"type":"disk","data":{"type":"SWAP"}}`,               // disk falls back to type and lowercases
		`{"type":"disk","data":{"action":"grow"}}`,             // unknown action
		`{"type":"port-forward","portForward":{"action":"x"}}`, // unknown action
		`{"type":"snapshot","snapshot":{"action":"save","name":"x"}}`,
	} {
		req := parseControlLine(t, []byte(line))
		for _, s := range []*ControlServer{hardened, sandboxed} {
			if resp := s.controlPolicy().admit(req, []byte(line)); resp == nil {
				t.Errorf("%s: %s admitted %s", s.controlPolicy(), line, describeControl(req, []byte(line)))
			}
		}
		if resp := open.controlPolicy().admit(req, []byte(line)); resp != nil {
			t.Errorf("default policy refused %s: %s", line, resp.Error)
		}
	}

	// HTTP has no raw line; raw-only commands must not slip through.
	req := parseControlLine(t, []byte(`{"type":"disk","data":{"action":"list"}}`))
	if resp := hardened.handleRequest(req); !strings.Contains(resp.GetError(), "not permitted") {
		t.Errorf("handleRequest(disk) without raw = %v, want denial", resp)
	}
}

func TestControlAdmissionNoRunContext(t *testing.T) {
	var s ControlServer
	req := parseControlLine(t, []byte(`{"type":"bogus"}`))
	if resp := s.controlPolicy().admit(req, nil); resp != nil {
		t.Fatalf("admit() without run context = %q, want allowed", resp.Error)
	}
}

func handleStreamLine(t *testing.T, s *ControlServer, req *controlpb.ControlRequest, line []byte) *controlpb.ControlResponse {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	done := make(chan bool, 1)
	go func() {
		handled, _ := s.HandleStream(server, req, line)
		server.Close()
		done <- handled
	}()
	client.SetDeadline(time.Now().Add(5 * time.Second))
	reply, err := bufio.NewReader(client).ReadBytes('\n')
	if !<-done {
		t.Fatal("HandleStream did not handle a denied request")
	}
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var resp controlpb.ControlResponse
	if err := controlx.ProtoJSONUnmarshaler.Unmarshal(reply, &resp); err != nil {
		t.Fatalf("unmarshal %s: %v", reply, err)
	}
	return &resp
}

func serveControlLine(t *testing.T, s *ControlServer, line []byte) *controlpb.ControlResponse {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	go controlx.ServeConnection(server, s)
	client.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := client.Write(append(line, '\n')); err != nil {
		t.Fatalf("write: %v", err)
	}
	reply, err := bufio.NewReader(client).ReadBytes('\n')
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var resp controlpb.ControlResponse
	if err := controlx.ProtoJSONUnmarshaler.Unmarshal(reply, &resp); err != nil {
		t.Fatalf("unmarshal %s: %v", reply, err)
	}
	return &resp
}

// TestControlRulesComplete fails when a dispatch door handles a command
// type that controlRules does not classify, or the reverse.
func TestControlRulesComplete(t *testing.T) {
	doors := map[string]bool{
		"HandleStream": true, "HandleRaw": true, "handleRequest": true,
		"handleAgentCommand": true, "handleOCRSocketCommand": true,
	}
	dispatched := map[string]bool{}
	fset := token.NewFileSet()
	for _, file := range []string{"control_socket.go", "agent_control.go"} {
		f, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || !doors[fn.Name.Name] {
				continue
			}
			delete(doors, fn.Name.Name)
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.SwitchStmt:
					if !isReqType(n.Tag) {
						return true
					}
					for _, stmt := range n.Body.List {
						for _, e := range stmt.(*ast.CaseClause).List {
							addStringLit(t, dispatched, e)
						}
					}
				case *ast.BinaryExpr:
					if n.Op == token.EQL && isReqType(n.X) {
						addStringLit(t, dispatched, n.Y)
					}
				}
				return true
			})
		}
	}
	if len(doors) > 0 {
		t.Fatalf("dispatch functions not found: %v", doors)
	}
	for typ := range dispatched {
		if _, ok := controlRules[typ]; !ok {
			t.Errorf("command %q is dispatched but has no controlRules entry", typ)
		}
	}
	for typ := range controlRules {
		if !dispatched[typ] {
			t.Errorf("controlRules lists %q, which no dispatch door handles", typ)
		}
	}
}

func isReqType(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Type" {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == "req"
}

func addStringLit(t *testing.T, set map[string]bool, e ast.Expr) {
	t.Helper()
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		t.Errorf("dispatch compares req.Type with a non-literal %T", e)
		return
	}
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		t.Fatal(err)
	}
	set[s] = true
}

func TestSharedFolderApplierPolicy(t *testing.T) {
	// The applier refuses before touching the VM, so a zero VM is enough.
	for _, level := range []SandboxLevel{SandboxLevelMinimal, SandboxLevelStrict, SandboxLevelHostContainment} {
		a := newSharedFolderRuntimeApplier(vz.VZVirtualMachine{}, dispatch.Queue{}, SandboxPolicy{Level: level})
		if _, err := a.Apply(nil); err == nil || !strings.Contains(err.Error(), "not permitted") {
			t.Errorf("level %s: Apply() error = %v, want policy refusal", level, err)
		}
	}
	a := newSharedFolderRuntimeApplier(vz.VZVirtualMachine{}, dispatch.Queue{}, SandboxPolicy{})
	if _, err := a.Apply(nil); err == nil || strings.Contains(err.Error(), "not permitted") {
		t.Errorf("no policy: Apply() error = %v, want vm not initialized", err)
	}
}

func TestSnapshotCommandValidatesName(t *testing.T) {
	var s ControlServer
	for _, action := range []string{"save", "restore", "delete"} {
		for _, name := range []string{"../x", "a/b", "..", `a\b`} {
			resp := s.handleSnapshotCommand(&controlpb.SnapshotCommand{Action: action, Name: name})
			if !strings.Contains(resp.GetError(), "snapshot name") {
				t.Errorf("snapshot %s %q = %v, want name error", action, name, resp)
			}
		}
	}
}

// TestSharedFolderMutatorsOutsideDispatch covers the callers that
// apply shared folders without going through a dispatch door.
func TestSharedFolderMutatorsOutsideDispatch(t *testing.T) {
	hc := vmrun.HostConfig{VMDir: "/nonexistent", SandboxLevel: "minimal", Hardened: true}
	s := &ControlServer{}
	s.SetRunContext(vmrun.RunConfig{}, hc)
	if _, err := s.applySharedFoldersToRunningVM(nil); err == nil || !strings.Contains(err.Error(), "not permitted") {
		t.Errorf("ControlServer.applySharedFoldersToRunningVM() error = %v, want policy refusal", err)
	}
	tb := &VMToolbar{hc: hc}
	if _, err := tb.applySharedFoldersToVM(nil); err == nil || !strings.Contains(err.Error(), "not permitted") {
		t.Errorf("VMToolbar.applySharedFoldersToVM() error = %v, want policy refusal", err)
	}
}
