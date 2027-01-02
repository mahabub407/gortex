package goarity

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestBuildTogether(t *testing.T) {
	const (
		none = ""
		cgo  = "package p\n\nimport \"C\"\n"
	)
	cases := []struct {
		name         string
		aName, aTags string
		bName, bTags string
		want         bool
	}{
		{"no constraints", "a.go", none, "b.go", none, true},
		{"one is constrained", "a_windows.go", none, "b.go", none, true},
		{"two systems by name", "a_linux.go", none, "b_windows.go", none, false},
		{"two architectures by name", "a_amd64.go", none, "b_arm64.go", none, false},
		{"system and architecture", "a_linux.go", none, "b_arm64.go", none, true},
		{"no such port", "a_windows.go", none, "b_s390x.go", none, false},
		{"unix is not a file name suffix", "a_unix.go", none, "b_windows.go", none, true},
		{"unix tag and windows name", "a_unix.go", "//go:build unix", "b_windows.go", none, false},
		{"unix tag and darwin name", "a.go", "//go:build unix", "b_darwin.go", none, true},
		{"opposite tags", "a.go", "//go:build unix", "b.go", "//go:build !unix", false},
		{"android builds linux files", "a_linux.go", none, "b_android.go", none, true},
		{"name and tag of one file conflict", "a_linux.go", "//go:build windows", "b.go", none, false},
		{"test files", "a_linux_test.go", none, "b_windows_test.go", none, false},
		{"custom tag", "a.go", "//go:build llama", "b.go", none, true},
		{"custom tag negated", "a.go", "//go:build llama", "b.go", "//go:build !llama", false},
		{"two custom tags", "a.go", "//go:build llama", "b.go", "//go:build onnx && !cuda", true},
		{"more custom tags than are tried", "a.go", "//go:build a && b", "b.go", "//go:build c && d", true},
		{"many tags and two systems by name", "a_linux.go", "//go:build a && b", "b_windows.go", "//go:build c && d", false},
		{"many tags and two systems by tag", "a.go", "//go:build linux && (a || b)", "b.go", "//go:build !linux && !(c && d)", false},
		{"many tags and one system", "a_linux.go", "//go:build a && b", "b.go", "//go:build linux && c && d", true},
		{"many tags that may replace the system", "a_linux.go", "//go:build a && b", "b.go", "//go:build windows || c || d", true},
		{"many tags and a negated group", "a_linux.go", "//go:build a && b", "b.go", "//go:build !(linux || c || d)", false},
		{"many tags and two releases", "a.go", "//go:build go1.25 && a && b", "b.go", "//go:build !go1.21 && c && d", false},
		{"many tags and cgo", "a.go", "//go:build a && b && c && d\n\n" + cgo, "b.go", "//go:build !cgo", false},
		{"many tags in the old syntax", "a.go", "// +build linux\n// +build a b", "b_windows.go", "// +build c d", false},
		{"old syntax", "a.go", "// +build linux", "b.go", "// +build windows", false},
		{"release", "a.go", "//go:build go1.22", "b.go", "//go:build !go1.22", false},
		{"releases that cannot both hold", "a.go", "//go:build go1.25", "b.go", "//go:build !go1.21", false},
		{"releases that can", "a.go", "//go:build go1.21", "b.go", "//go:build !go1.25", true},
		{"cgo by import", "a.go", cgo, "b.go", "//go:build !cgo", false},
		{"cgo by tag", "a.go", "//go:build cgo", "b.go", cgo, true},
	}
	source := func(name, text string) Source {
		if !strings.HasSuffix(text, cgo) {
			text += "\n\npackage p\n"
		}
		return Source{Name: "/repo/p/" + name, Text: []byte(text)}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, b := source(tc.aName, tc.aTags), source(tc.bName, tc.bTags)
			assert.Equal(t, tc.want, BuildTogether(a, b))
			assert.Equal(t, tc.want, BuildTogether(b, a), "order must not matter")
		})
	}
}

func TestConstraint(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"none":              {"package p\n", ""},
		"go build":          {"// A comment.\n\n//go:build linux && !cgo\n\npackage p\n", "linux && !cgo"},
		"older lines":       {"// +build linux darwin\n// +build special\n\npackage p\n", "(linux || darwin) && special"},
		"both forms":        {"//go:build linux\n// +build linux\n\npackage p\n", "linux"},
		"cgo":               {"package p\n\nimport \"C\"\n", "cgo"},
		"go build and cgo":  {"//go:build linux || darwin\n\npackage p\n\nimport \"C\"\n", "(linux || darwin) && cgo"},
		"below the package": {"package p\n\n//go:build linux\n", ""},
		"in a string":       {"package p\n\nconst s = `\n//go:build linux\n`\n", ""},
		"broken file":       {"//go:build linux\n\npackage p\n\nfunc {\n", "linux"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, Constraint([]byte(tc.text)))
		})
	}
}

func TestNameLimitsBuild(t *testing.T) {
	for name, want := range map[string]bool{
		"x.go": false, "linux.go": false, "x_test.go": false, "x_other.go": false, "x_unix.go": false,
		"x_linux.go": true, "x_linux_test.go": true, "x_arm64.go": true, "x_windows_amd64.go": true,
	} {
		assert.Equal(t, want, NameLimitsBuild(name), name)
	}
}
