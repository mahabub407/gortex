package languages

import (
	"testing"

	"github.com/zzet/gortex/internal/graph"
)

func TestGoMCPToolDispatch_RegistrationAndDispatch(t *testing.T) {
	src := `package mcp

import "github.com/mark3labs/mcp-go/mcp"

type Server struct{}

func (s *Server) handleReadFile() {}
func (s *Server) handleChangeSession() {}

func (s *Server) registerCodingTools() {
	s.addTool(mcp.NewTool("read_file"), s.handleReadFile)
	s.addTool(mcp.NewTool(changeToolName), s.handleChangeSession)
}

func TestReadFile(t *testing.T) {
	callTool(t, srv, "read_file", map[string]any{})
	callTool(t, srv, spec.Legacy, map[string]any{})
	callTool(t, srv, "ghost_tool", map[string]any{})
}
`
	fix := runGoExtract(t, src)
	calls := fix.edgesByKind[graph.EdgeCalls]
	byFrom := map[string][]*graph.Edge{}
	for _, e := range calls {
		byFrom[e.From] = append(byFrom[e.From], e)
	}

	// Registration: literal key + handler stamped on the addTool edge.
	// (The inner mcp.NewTool calls emit their own edges; only the
	// addTool edges carry the registry stamp.)
	var reg []*graph.Edge
	for _, e := range byFrom["pkg/foo.go::Server.registerCodingTools"] {
		if v, _ := e.Meta["via"].(string); v == mcpToolRegisterVia {
			reg = append(reg, e)
		}
	}
	if len(reg) != 2 {
		t.Fatalf("expected 2 registration edges, got %d", len(reg))
	}
	lit := reg[0]
	if v, _ := lit.Meta["via"].(string); v != mcpToolRegisterVia {
		t.Errorf("registration via = %q (want %q)", v, mcpToolRegisterVia)
	}
	if v, _ := lit.Meta["mcp_registration_key"].(string); v != "read_file" {
		t.Errorf("registration key = %q (want read_file)", v)
	}
	if v, _ := lit.Meta["mcp_handler"].(string); v != "handleReadFile" {
		t.Errorf("registration handler = %q (want handleReadFile)", v)
	}
	if v, _ := lit.Meta["mcp_key_origin"].(string); v != "literal" {
		t.Errorf("registration origin = %q (want literal)", v)
	}
	// Computed registration key: recorded, never asserted as literal.
	computed := reg[1]
	if v, _ := computed.Meta["mcp_key_origin"].(string); v != "computed" {
		t.Errorf("computed registration origin = %q (want computed)", v)
	}
	if v, _ := computed.Meta["mcp_key_ref"].(string); v != "changeToolName" {
		t.Errorf("computed registration ref = %q (want changeToolName)", v)
	}

	// Dispatch: literal key stamped on the callTool edge, the
	// selector-keyed call recorded as computed, unknown literal kept.
	var disp []*graph.Edge
	for _, e := range byFrom["pkg/foo.go::TestReadFile"] {
		if v, _ := e.Meta["via"].(string); v == mcpToolDispatchVia {
			disp = append(disp, e)
		}
	}
	if len(disp) != 3 {
		t.Fatalf("expected 3 dispatch edges, got %d", len(disp))
	}
	if v, _ := disp[0].Meta["via"].(string); v != mcpToolDispatchVia {
		t.Errorf("dispatch via = %q (want %q)", v, mcpToolDispatchVia)
	}
	if v, _ := disp[0].Meta["mcp_registration_key"].(string); v != "read_file" {
		t.Errorf("dispatch key = %q (want read_file)", v)
	}
	if v, _ := disp[0].Meta["mcp_dispatcher"].(string); v != "callTool" {
		t.Errorf("dispatch dispatcher = %q (want callTool)", v)
	}
	if v, _ := disp[1].Meta["mcp_key_origin"].(string); v != "computed" {
		t.Errorf("computed dispatch origin = %q (want computed)", v)
	}
	if v, _ := disp[1].Meta["mcp_key_ref"].(string); v != "spec.Legacy" {
		t.Errorf("computed dispatch ref = %q (want spec.Legacy)", v)
	}
	if v, _ := disp[2].Meta["mcp_registration_key"].(string); v != "ghost_tool" {
		t.Errorf("unknown dispatch key = %q (want ghost_tool)", v)
	}
}
