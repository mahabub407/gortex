//go:build !gortex_indexer_sharded || gortex_indexer_shard2

package indexer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/zzet/gortex/internal/config"
	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/search"
)

// setupRepoWithMCPToolDispatch creates a repo with an MCP-style tool
// registry: registerTools registers "read_file" (and the alias
// "read_file_legacy") to Server.handleReadFile, a test reaches the
// handler only through the string-keyed callTool helper, and a second
// test calls the handler directly.
func setupRepoWithMCPToolDispatch(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	writeFile(t, filepath.Join(dir, "go.mod"), "module example.com/"+name+"\n\ngo 1.22\n")
	writeFile(t, filepath.Join(dir, "tools.go"), `package main

type Server struct{}

type Tool struct{ Name string }

func NewTool(name string) Tool { return Tool{Name: name} }

func (s *Server) handleReadFile() string { return "file" }

func (s *Server) addTool(tool Tool, handler func() string) {}

func (s *Server) registerTools() {
	s.addTool(NewTool("read_file"), s.handleReadFile)
	s.addTool(NewTool("read_file_legacy"), s.handleReadFile)
	s.addTool(NewTool("ghost_tool"), s.handleReadFile)
}
`)
	writeFile(t, filepath.Join(dir, "tools_test.go"), `package main

import "testing"

func callTool(t *testing.T, srv *Server, name string) string {
	return name
}

func TestReadFileDispatch(t *testing.T) {
	srv := &Server{}
	srv.registerTools()
	if got := callTool(t, srv, "read_file"); got != "read_file" {
		t.Fatalf("want read_file, got %q", got)
	}
}

func TestReadFileAliasDispatch(t *testing.T) {
	srv := &Server{}
	if got := callTool(t, srv, "read_file_legacy"); got != "read_file_legacy" {
		t.Fatalf("want read_file_legacy, got %q", got)
	}
}

func TestReadFileDirect(t *testing.T) {
	srv := &Server{}
	if got := srv.handleReadFile(); got != "file" {
		t.Fatalf("want file, got %q", got)
	}
}

func TestReadFileUnknownKey(t *testing.T) {
	srv := &Server{}
	if got := callTool(t, srv, "no_such_tool"); got != "no_such_tool" {
		t.Fatalf("want no_such_tool, got %q", got)
	}
}
`)
	return dir
}

// TestMultiIndexer_IndexAll_MCPToolDispatchTestEdges verifies issue #555
// end to end: a test that reaches a handler only through the string-keyed
// tool dispatcher gains an EdgeTests edge to that handler, so
// change.tests returns it as a covering test.
func TestMultiIndexer_IndexAll_MCPToolDispatchTestEdges(t *testing.T) {
	repo := setupRepoWithMCPToolDispatch(t, "repo-mcp")

	tmpCfg := filepath.Join(t.TempDir(), "config.yaml")
	gc := &config.GlobalConfig{
		Repos: []config.RepoEntry{
			{Path: repo, Name: "repo-mcp"},
		},
	}
	pinRepoYAMLSlugs(gc)
	gc.SetConfigPath(tmpCfg)
	require.NoError(t, gc.Save())

	cm, err := config.NewConfigManager(tmpCfg)
	require.NoError(t, err)

	g := graph.New()
	mi := NewMultiIndexer(g, newTestRegistry(), search.NewNull(), cm, zap.NewNop())

	results, err := mi.IndexAll()
	require.NoError(t, err)
	require.Len(t, results, 1)

	handlerSuffix := "::Server.handleReadFile"
	testEdgeFrom := map[string]bool{}
	var dispatchCalls []*graph.Edge
	for e := range g.EdgesByKind(graph.EdgeTests) {
		if e == nil || !strings.HasSuffix(e.To, handlerSuffix) {
			continue
		}
		testEdgeFrom[e.From] = true
	}
	for e := range g.EdgesByKind(graph.EdgeCalls) {
		if e == nil || e.Meta == nil || !strings.HasSuffix(e.To, handlerSuffix) {
			continue
		}
		if by, _ := e.Meta["synthesized_by"].(string); by == "mcp-tool-dispatch" {
			dispatchCalls = append(dispatchCalls, e)
		}
	}

	// The dispatching tests reach the handler; the unknown-key test
	// does not (its key has no registration).
	assert.True(t, testEdgeFrom[findTestEdgeFrom(t, g, "TestReadFileDispatch")], "dispatch test should cover handleReadFile")
	assert.True(t, testEdgeFrom[findTestEdgeFrom(t, g, "TestReadFileAliasDispatch")], "alias dispatch test should cover handleReadFile")
	assert.True(t, testEdgeFrom[findTestEdgeFrom(t, g, "TestReadFileDirect")], "direct-call test edge must stay unchanged")
	assert.False(t, testEdgeFrom[findTestEdgeFrom(t, g, "TestReadFileUnknownKey")], "unknown key must not gain a test edge")

	// The synthesized call edges carry the issue's provenance.
	require.Len(t, dispatchCalls, 2, "one synthesized call edge per dispatching test")
	keys := map[string]bool{}
	for _, e := range dispatchCalls {
		keys[e.Meta["registration_key"].(string)] = true
		assert.Equal(t, "registry_dispatch", e.Meta["coverage_source"])
		assert.Equal(t, "callTool", e.Meta["dispatcher"])
	}
	assert.True(t, keys["read_file"] && keys["read_file_legacy"], "both keys should be joined, got %v", keys)
}

// findTestEdgeFrom returns the node ID of the test function with the
// given name, or "" when it is absent (the assertion then fails).
func findTestEdgeFrom(t *testing.T, g *graph.Graph, name string) string {
	t.Helper()
	for _, n := range g.AllNodes() {
		if n != nil && n.Name == name {
			return n.ID
		}
	}
	return ""
}
