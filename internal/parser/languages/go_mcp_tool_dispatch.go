package languages

import (
	"strings"

	sitter "github.com/zzet/gortex/internal/parser/tsitter"

	"github.com/zzet/gortex/internal/graph"
)

// MCP tool-registry dispatch (issue #555). The Go extractor stamps two
// shapes of EdgeCalls so the resolver can join them without reading
// source again:
//
//   - registration: `s.addTool(mcp.NewTool("read_file", ...),
//     s.handleReadFile)` — via "mcp-tool-register", with the tool name
//     as mcp_registration_key and the handler method as mcp_handler.
//   - dispatch: `callTool(t, srv, "read_file", ...)` —
//     via "mcp-tool-dispatch", with the same key. callToolByName carries
//     the key as its fourth argument instead of its third.
//
// Only a string literal pins a key. A variable, constant, or computed
// expression is recorded as mcp_key_origin "computed" with the argument
// text in mcp_key_ref, and the resolver never asserts it as exact.

const (
	mcpToolRegisterVia = "mcp-tool-register"
	mcpToolDispatchVia = "mcp-tool-dispatch"
)

// goMCPToolDispatchKey reads the tool-name argument of a callTool /
// callToolByName call. keyPos is 0-based. It returns the key and its
// origin: "literal" when the argument is a string literal, "computed"
// when it is anything else (a variable such as spec.Legacy, a selector,
// or a call), in which case key is "" and ref carries the argument text.
func goMCPToolDispatchKey(callNode *sitter.Node, keyPos int, src []byte) (key, origin, ref string) {
	arg := goCallArg(callNode, keyPos)
	if arg == nil {
		return "", "computed", ""
	}
	if lit, ok := goStringLiteralValue(arg, src); ok {
		return lit, "literal", ""
	}
	return "", "computed", arg.Content(src)
}

// goMCPToolRegistration reads one addTool / addControlTool call. It
// returns the tool name, the handler method name, and the key origin.
// The name comes from the first string literal inside the first
// argument (the mcp.NewTool call); the handler is the trailing
// identifier of the second argument (`s.handleReadFile` ->
// "handleReadFile"). Either side may be computed: a non-literal name
// yields origin "computed" with the argument text in ref, and a
// non-identifier handler (a closure, a variable) yields handler "".
func goMCPToolRegistration(callNode *sitter.Node, src []byte) (key, handler, origin, ref string) {
	first := goCallArg(callNode, 0)
	if first == nil {
		return "", "", "computed", ""
	}
	if first.Type() == "call_expression" {
		if fn := first.ChildByFieldName("function"); fn != nil && strings.HasSuffix(goTemporalNameFromExpr(fn, src), "NewTool") {
			if lit, ok := firstStringLiteralArg(first, src); ok {
				key, origin = lit, "literal"
			}
		}
	}
	if key == "" {
		origin = "computed"
		// Report the argument that would have been the name, not
		// the whole NewTool call around it: `changeToolName`,
		// not `mcp.NewTool(changeToolName)`.
		ref = first.Content(src)
		if first.Type() == "call_expression" {
			if inner := goCallArg(first, 0); inner != nil {
				ref = inner.Content(src)
			}
		}
	}
	second := goCallArg(callNode, 1)
	if second != nil {
		handler = goTemporalNameFromExpr(second, src)
	}
	return key, handler, origin, ref
}

// goCallArg returns the n-th (0-based) positional argument of a call
// expression, or nil when there is none.
func goCallArg(callNode *sitter.Node, n int) *sitter.Node {
	if callNode == nil || callNode.Type() != "call_expression" {
		return nil
	}
	args := callNode.ChildByFieldName("arguments")
	if args == nil {
		return nil
	}
	if n < 0 || n >= int(args.NamedChildCount()) {
		return nil
	}
	return args.NamedChild(n)
}

// applyGoMCPToolMeta stamps the registry / dispatch facts a deferred
// call captured onto its emitted EdgeCalls, so the resolver's
// mcp-tool-dispatch pass can join registration keys to dispatch sites.
func applyGoMCPToolMeta(edge *graph.Edge, c goDeferredCall) {
	if edge == nil || c.mcpKind == "" {
		return
	}
	if edge.Meta == nil {
		edge.Meta = map[string]any{}
	}
	switch c.mcpKind {
	case "register":
		edge.Meta["via"] = mcpToolRegisterVia
		edge.Meta["mcp_registration_key"] = c.mcpKey
		edge.Meta["mcp_handler"] = c.mcpHandler
	case "dispatch":
		edge.Meta["via"] = mcpToolDispatchVia
		edge.Meta["mcp_registration_key"] = c.mcpKey
		edge.Meta["mcp_dispatcher"] = c.mcpDispatcher
	}
	edge.Meta["mcp_key_origin"] = c.mcpKeyOrigin
	if c.mcpKeyRef != "" {
		edge.Meta["mcp_key_ref"] = c.mcpKeyRef
	}
}
