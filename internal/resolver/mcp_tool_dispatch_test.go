package resolver

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zzet/gortex/internal/graph"
)

func mcpToolHandler(g *graph.Graph, id, file, receiver, name string) {
	meta := map[string]any{}
	if receiver != "" {
		meta["receiver"] = receiver
	}
	g.AddNode(&graph.Node{ID: id, Kind: graph.KindMethod, Name: name, FilePath: file, Meta: meta})
}

func mcpToolRegistration(g *graph.Graph, fromID, file string, line int, key, handler string) {
	if g.GetNode(fromID) == nil {
		g.AddNode(&graph.Node{ID: fromID, Kind: graph.KindFunction, Name: lastSeg(fromID), FilePath: file})
	}
	g.AddEdge(&graph.Edge{From: fromID, To: "unresolved::*.addTool", Kind: graph.EdgeCalls, FilePath: file, Line: line,
		Meta: map[string]any{"via": mcpToolRegisterVia, "mcp_registration_key": key, "mcp_handler": handler, "mcp_key_origin": "literal"}})
}

func mcpToolDispatch(g *graph.Graph, fromID, file string, line int, key, dispatcher, origin string) {
	if g.GetNode(fromID) == nil {
		g.AddNode(&graph.Node{ID: fromID, Kind: graph.KindFunction, Name: lastSeg(fromID), FilePath: file})
	}
	g.AddEdge(&graph.Edge{From: fromID, To: "unresolved::callTool", Kind: graph.EdgeCalls, FilePath: file, Line: line,
		Meta: map[string]any{"via": mcpToolDispatchVia, "mcp_registration_key": key, "mcp_dispatcher": dispatcher, "mcp_key_origin": origin}})
}

func synthMCPToolEdge(g graph.Store, from, to string) *graph.Edge {
	for e := range g.EdgesByKind(graph.EdgeCalls) {
		if e == nil || e.From != from || e.To != to || e.Meta == nil {
			continue
		}
		if by, _ := e.Meta[MetaSynthesizedBy].(string); by == SynthMCPToolDispatch {
			return e
		}
	}
	return nil
}

func TestResolveMCPToolDispatchCalls_ExactKey(t *testing.T) {
	g := graph.New()
	mcpToolHandler(g, "internal/mcp/tools_fileops.go::Server.handleReadFile", "internal/mcp/tools_fileops.go", "Server", "handleReadFile")
	mcpToolRegistration(g, "internal/mcp/tools_coding.go::Server.registerCodingTools", "internal/mcp/tools_coding.go", 10, "read_file", "handleReadFile")
	mcpToolDispatch(g, "internal/mcp/read_file_physical_evidence_test.go::TestReadFilePhysicalEvidenceHashesFullDiskBuffer", "internal/mcp/read_file_physical_evidence_test.go", 23, "read_file", "callTool", "literal")

	n := ResolveMCPToolDispatchCalls(g)
	require.Equal(t, 1, n)

	edge := synthMCPToolEdge(g, "internal/mcp/read_file_physical_evidence_test.go::TestReadFilePhysicalEvidenceHashesFullDiskBuffer", "internal/mcp/tools_fileops.go::Server.handleReadFile")
	require.NotNil(t, edge, "dispatch binds to the registered handler")
	assert.Equal(t, ConfidenceHeuristic, edge.Confidence)
	assert.Equal(t, "registry_dispatch", edge.Meta["coverage_source"])
	assert.Equal(t, "callTool", edge.Meta["dispatcher"])
	assert.Equal(t, "read_file", edge.Meta["registration_key"])
	assert.Equal(t, "Server.handleReadFile", edge.Meta["handler"])
	assert.Equal(t, ProvenanceHeuristic, edge.Meta[MetaProvenance])
}

func TestResolveMCPToolDispatchCalls_AliasKeysShareHandler(t *testing.T) {
	// Two keys registered to the same handler both reach it.
	g := graph.New()
	mcpToolHandler(g, "a.go::Server.handleReadFile", "a.go", "Server", "handleReadFile")
	mcpToolRegistration(g, "a.go::Server.registerCodingTools", "a.go", 10, "read_file", "handleReadFile")
	mcpToolRegistration(g, "a.go::Server.registerCodingTools", "a.go", 11, "read_file_legacy", "handleReadFile")
	mcpToolDispatch(g, "a_test.go::TestA", "a_test.go", 20, "read_file", "callTool", "literal")
	mcpToolDispatch(g, "a_test.go::TestB", "a_test.go", 21, "read_file_legacy", "callToolByName", "literal")

	require.Equal(t, 2, ResolveMCPToolDispatchCalls(g))
	assert.NotNil(t, synthMCPToolEdge(g, "a_test.go::TestA", "a.go::Server.handleReadFile"))
	assert.NotNil(t, synthMCPToolEdge(g, "a_test.go::TestB", "a.go::Server.handleReadFile"))
}

func TestResolveMCPToolDispatchCalls_UnknownAndComputedKeysEmitNothing(t *testing.T) {
	g := graph.New()
	mcpToolHandler(g, "a.go::Server.handleReadFile", "a.go", "Server", "handleReadFile")
	mcpToolRegistration(g, "a.go::Server.registerCodingTools", "a.go", 10, "read_file", "handleReadFile")
	mcpToolDispatch(g, "a_test.go::TestUnknown", "a_test.go", 20, "ghost_tool", "callTool", "literal")
	mcpToolDispatch(g, "a_test.go::TestComputed", "a_test.go", 21, "", "callTool", "computed")

	assert.Equal(t, 0, ResolveMCPToolDispatchCalls(g))
}

func TestResolveMCPToolDispatchCalls_AmbiguousKeyIsLowConfidence(t *testing.T) {
	// One key registered to two handlers: both are reached, but at
	// the ambiguous tier rather than asserted as exact.
	g := graph.New()
	mcpToolHandler(g, "a.go::Server.handleReadFile", "a.go", "Server", "handleReadFile")
	mcpToolHandler(g, "a.go::Server.handleReadText", "a.go", "Server", "handleReadText")
	mcpToolRegistration(g, "a.go::Server.registerCodingTools", "a.go", 10, "read_file", "handleReadFile")
	mcpToolRegistration(g, "a.go::Server.registerCodingTools", "a.go", 11, "read_file", "handleReadText")
	mcpToolDispatch(g, "a_test.go::TestA", "a_test.go", 20, "read_file", "callTool", "literal")

	require.Equal(t, 2, ResolveMCPToolDispatchCalls(g))
	for _, to := range []string{"a.go::Server.handleReadFile", "a.go::Server.handleReadText"} {
		edge := synthMCPToolEdge(g, "a_test.go::TestA", to)
		require.NotNil(t, edge, "ambiguous key reaches %s", to)
		assert.Equal(t, mcpToolAmbiguousConfidence, edge.Confidence)
		assert.Equal(t, "AMBIGUOUS", edge.ConfidenceLabel)
	}
}

func TestResolveMCPToolDispatchCalls_DirectCallIsNotDuplicated(t *testing.T) {
	g := graph.New()
	mcpToolHandler(g, "a.go::Server.handleReadFile", "a.go", "Server", "handleReadFile")
	mcpToolRegistration(g, "a.go::Server.registerCodingTools", "a.go", 10, "read_file", "handleReadFile")
	mcpToolDispatch(g, "a_test.go::TestA", "a_test.go", 20, "read_file", "callTool", "literal")
	// The test also calls the handler directly.
	g.AddEdge(&graph.Edge{From: "a_test.go::TestA", To: "a.go::Server.handleReadFile", Kind: graph.EdgeCalls, FilePath: "a_test.go"})

	assert.Equal(t, 0, ResolveMCPToolDispatchCalls(g))
}

func TestResolveMCPToolDispatchCalls_NonTestCallerStillGetsCallEdge(t *testing.T) {
	// A non-test caller dispatching through the registry gains the
	// call edge too; the test pass later turns only test callers
	// into EdgeTests edges.
	g := graph.New()
	mcpToolHandler(g, "a.go::Server.handleReadFile", "a.go", "Server", "handleReadFile")
	mcpToolRegistration(g, "a.go::Server.registerCodingTools", "a.go", 10, "read_file", "handleReadFile")
	mcpToolDispatch(g, "a.go::Run", "a.go", 20, "read_file", "callTool", "literal")

	require.Equal(t, 1, ResolveMCPToolDispatchCalls(g))
	assert.NotNil(t, synthMCPToolEdge(g, "a.go::Run", "a.go::Server.handleReadFile"))
}

func TestResolveMCPToolDispatchCalls_ComputedRegistrationIsNotJoined(t *testing.T) {
	// A registration whose key is a variable (origin computed) is
	// never asserted as an exact join.
	g := graph.New()
	mcpToolHandler(g, "a.go::Server.handleChangeSession", "a.go", "Server", "handleChangeSession")
	if g.GetNode("a.go::Server.register") == nil {
		g.AddNode(&graph.Node{ID: "a.go::Server.register", Kind: graph.KindFunction, Name: "register", FilePath: "a.go"})
	}
	g.AddEdge(&graph.Edge{From: "a.go::Server.register", To: "unresolved::*.addTool", Kind: graph.EdgeCalls, FilePath: "a.go",
		Meta: map[string]any{"via": mcpToolRegisterVia, "mcp_registration_key": "", "mcp_handler": "handleChangeSession", "mcp_key_origin": "computed", "mcp_key_ref": "changeToolName"}})
	mcpToolDispatch(g, "a_test.go::TestA", "a_test.go", 20, "change_session", "callTool", "literal")

	assert.Equal(t, 0, ResolveMCPToolDispatchCalls(g))
}
