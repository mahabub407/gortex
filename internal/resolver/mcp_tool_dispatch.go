package resolver

import (
	"strings"

	"github.com/zzet/gortex/internal/graph"
)

// mcpToolDispatchVia is the Meta["via"] tag the Go extractor stamps on a
// string-keyed MCP tool dispatch call — `callTool(t, srv, "read_file",
// ...)` / `callToolByName(t, srv, ctx, "read_file", ...)` — and on a
// tool registration — `s.addTool(mcp.NewTool("read_file", ...),
// s.handleReadFile)`. The registration edge carries
// mcp_registration_key + mcp_handler; the dispatch edge carries the same
// key plus mcp_dispatcher. Both carry mcp_key_origin: "literal" when the
// key is a string literal, "computed" when it is a variable or other
// expression (mcp_key_ref then holds the argument text).

const (
	mcpToolRegisterVia = "mcp-tool-register"
	mcpToolDispatchVia = "mcp-tool-dispatch"
)

// mcpToolAmbiguousConfidence is the confidence of an edge whose key is
// registered to more than one handler: the key alone cannot say which
// handler runs, so it is reported at the ambiguous tier rather than
// asserted as exact.
const mcpToolAmbiguousConfidence = 0.3

// ResolveMCPToolDispatchCalls binds string-keyed MCP tool dispatch sites
// to the handlers registered under the same key, emitting one EdgeCalls
// per (caller, handler) pair. A test caller that reaches a handler this
// way gains an EdgeTests edge from the test pass that runs after the
// framework synthesizers, so `change.tests` returns it as a covering
// test for the handler.
//
// Exact joins (one handler for the key) land at the heuristic tier.
// Ambiguous joins (one key, several handlers) land at the ambiguous
// tier, one edge per handler. Unknown keys and computed keys (no literal
// to join on) emit nothing. Direct-call edges are left untouched, and a
// dispatch site that already reaches its handler directly gains no
// duplicate edge.
//
// Returns the number of edges emitted.
func ResolveMCPToolDispatchCalls(g graph.Store) int {
	if g == nil {
		return 0
	}
	// Registration index: key -> handler method names, in first-seen order.
	registrations := map[string][]string{}
	seenHandler := map[string]map[string]bool{}
	for e := range g.EdgesByKind(graph.EdgeCalls) {
		if e == nil || e.Meta == nil {
			continue
		}
		if v, _ := e.Meta["via"].(string); v != mcpToolRegisterVia {
			continue
		}
		if origin, _ := e.Meta["mcp_key_origin"].(string); origin != "literal" {
			continue
		}
		key, _ := e.Meta["mcp_registration_key"].(string)
		handler, _ := e.Meta["mcp_handler"].(string)
		if key == "" || handler == "" {
			continue
		}
		if seenHandler[key] == nil {
			seenHandler[key] = map[string]bool{}
		}
		if seenHandler[key][handler] {
			continue
		}
		seenHandler[key][handler] = true
		registrations[key] = append(registrations[key], handler)
	}
	if len(registrations) == 0 {
		return 0
	}

	// Handler index: method name -> method nodes. The registration
	// records only the trailing identifier (`s.handleReadFile` ->
	// "handleReadFile"), so resolve by name and prefer a method whose
	// receiver type is Server when several types share the name.
	methodsByName := map[string][]*graph.Node{}
	for _, n := range nodesByKindsOrAll(g, graph.KindMethod, graph.KindFunction) {
		if n == nil || n.Name == "" {
			continue
		}
		methodsByName[n.Name] = append(methodsByName[n.Name], n)
	}

	// Existing direct edges, so a dispatch site that already reaches
	// its handler directly gains no duplicate.
	existing := map[string]bool{}
	for e := range g.EdgesByKind(graph.EdgeCalls) {
		if e == nil || e.IsSpeculative() || graph.IsUnresolvedTarget(e.To) {
			continue
		}
		existing[e.From+"\x00"+e.To] = true
	}

	var batch []*graph.Edge
	seen := map[string]bool{}
	for e := range g.EdgesByKind(graph.EdgeCalls) {
		if e == nil || e.Meta == nil {
			continue
		}
		if v, _ := e.Meta["via"].(string); v != mcpToolDispatchVia {
			continue
		}
		// Never re-emit from this pass's own output.
		if by, _ := e.Meta[MetaSynthesizedBy].(string); by == SynthMCPToolDispatch {
			continue
		}
		if origin, _ := e.Meta["mcp_key_origin"].(string); origin != "literal" {
			continue
		}
		key, _ := e.Meta["mcp_registration_key"].(string)
		dispatcher, _ := e.Meta["mcp_dispatcher"].(string)
		handlers := registrations[key]
		if key == "" || len(handlers) == 0 {
			continue
		}
		ambiguous := len(handlers) > 1
		for _, handlerName := range handlers {
			targets := mcpToolHandlerNodes(methodsByName[handlerName])
			if len(targets) == 0 {
				continue
			}
			ambiguous = ambiguous || len(targets) > 1
			for _, target := range targets {
				k := e.From + "\x00" + target.ID
				if existing[k] || seen[k] {
					continue
				}
				seen[k] = true
				confidence := ConfidenceHeuristic
				if ambiguous {
					confidence = mcpToolAmbiguousConfidence
				}
				edge := &graph.Edge{
					From:            e.From,
					To:              target.ID,
					Kind:            graph.EdgeCalls,
					FilePath:        e.FilePath,
					Line:            e.Line,
					Origin:          graph.OriginASTInferred,
					Confidence:      confidence,
					ConfidenceLabel: graph.ConfidenceLabelFor(graph.EdgeCalls, confidence),
					Meta: map[string]any{
						"coverage_source":  "registry_dispatch",
						"dispatcher":       dispatcher,
						"registration_key": key,
						"handler":          mcpToolHandlerName(target),
					},
				}
				StampSynthesized(edge, SynthMCPToolDispatch)
				batch = append(batch, edge)
			}
		}
	}
	if len(batch) > 0 {
		g.AddBatch(nil, batch)
	}
	return len(batch)
}

// mcpToolHandlerNodes picks the method nodes for a handler name,
// preferring a Server method when several types share the name.
func mcpToolHandlerNodes(candidates []*graph.Node) []*graph.Node {
	if len(candidates) <= 1 {
		return candidates
	}
	var server []*graph.Node
	for _, n := range candidates {
		if n == nil {
			continue
		}
		if receiver, _ := n.Meta["receiver"].(string); receiver == "Server" || receiver == "*Server" {
			server = append(server, n)
		}
	}
	if len(server) > 0 {
		return server
	}
	return candidates
}

// mcpToolHandlerName renders a handler node as its qualified name,
// "Server.handleReadFile" when the receiver type is known.
func mcpToolHandlerName(n *graph.Node) string {
	if n == nil {
		return ""
	}
	if receiver, _ := n.Meta["receiver"].(string); receiver != "" {
		return strings.TrimPrefix(receiver, "*") + "." + n.Name
	}
	return n.Name
}
