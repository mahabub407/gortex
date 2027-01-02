package goarity

import (
	"go/build"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostBuilds(t *testing.T) {
	file := func(name, constraint string) Source {
		text := "package p\n"
		if constraint != "" {
			text = "//go:build " + constraint + "\n\n" + text
		}
		return Source{Name: name, Text: []byte(text)}
	}
	here, elsewhere := build.Default.GOOS, "windows"
	if here == elsewhere {
		elsewhere = "linux"
	}
	for name, tc := range map[string]struct {
		a, b          Source
		goflags       string
		plain, tagged bool
	}{
		"no constraint":        {a: file("a.go", ""), b: file("b.go", ""), plain: true, tagged: true},
		"this system":          {a: file("a.go", ""), b: file("b_"+here+".go", ""), plain: true, tagged: true},
		"another system":       {a: file("a.go", ""), b: file("b_"+elsewhere+".go", "")},
		"a tag":                {a: file("a.go", ""), b: file("b.go", "special"), tagged: true},
		"without a tag":        {a: file("a.go", ""), b: file("b.go", "!special"), plain: true, tagged: true},
		"tag of both":          {a: file("a.go", "special"), b: file("b.go", "special && "+here), tagged: true},
		"tags that exclude":    {a: file("a.go", "special"), b: file("b.go", "!special")},
		"many tags":            {a: file("a.go", "one && two"), b: file("b_"+here+".go", "three && four"), tagged: true},
		"many tags elsewhere":  {a: file("a.go", "one && two"), b: file("b_"+elsewhere+".go", "three && four")},
		"tag set by GOFLAGS":   {a: file("a.go", ""), b: file("b.go", "special"), goflags: "-mod=mod -tags=other,special", plain: true, tagged: true},
		"tag unset by GOFLAGS": {a: file("a.go", ""), b: file("b.go", "!special"), goflags: "--tags=special", tagged: true},
		"tag in quotes":        {a: file("a.go", ""), b: file("b.go", "special"), goflags: "'-tags=other,special'", plain: true, tagged: true},
		"tag unset in quotes":  {a: file("a.go", ""), b: file("b.go", "!special"), goflags: "'-tags=other,special'", tagged: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GOENV", "off")
			t.Setenv("GOFLAGS", tc.goflags)
			plain, tagged := NewHost().Builds(tc.a, tc.b)
			assert.Equal(t, tc.plain, plain, "plain")
			assert.Equal(t, tc.tagged, tagged, "tagged")
		})
	}
}

// The settings that go env -w saves count like those of the environment, which
// come first. The expected answers are those of go list with the same settings.
func TestHostReadsTheGoEnvFile(t *testing.T) {
	special := Source{Name: "a.go", Text: []byte("//go:build special\n\npackage p\n")}
	fallback := Source{Name: "b.go", Text: []byte("//go:build !special\n\npackage p\n")}
	cgo := Source{Name: "a.go", Text: []byte("//go:build cgo\n\npackage p\n")}
	saved := filepath.Join(t.TempDir(), "env")
	for name, tc := range map[string]struct {
		file, goenv, goflags string
		cgoEnabled           string
		src                  Source
		want                 bool
	}{
		"saved flags":            {file: "GOFLAGS=-tags=special\n", goenv: saved, src: special, want: true},
		"saved flags, fallback":  {file: "GOFLAGS=-tags=special\n", goenv: saved, src: fallback},
		"saved flags in quotes":  {file: "GOFLAGS='-tags=other,special'", goenv: saved, src: special, want: true},
		"among other lines":      {file: "# GOFLAGS=-tags=x\nGOPROXY=direct\nGOFLAGS=-tags=x\nGOFLAGS=-tags=special\n", goenv: saved, src: special, want: true},
		"comment":                {file: "#GOFLAGS=-tags=special\n", goenv: saved, src: fallback, want: true},
		"environment first":      {file: "GOFLAGS=-tags=special\n", goenv: saved, goflags: "-tags=other", src: fallback, want: true},
		"GOENV=off":              {file: "GOFLAGS=-tags=special\n", goenv: "off", src: fallback, want: true},
		"no such file":           {goenv: saved + "-missing", src: fallback, want: true},
		"saved system":           {file: "GOOS=plan9\nGOARCH=arm\n", goenv: saved, src: Source{Name: "x_plan9_arm.go", Text: []byte("package p\n")}, want: true},
		"another system, no cgo": {file: "GOOS=plan9\nGOARCH=arm\n", goenv: saved, src: cgo},
		"another system, cgo":    {file: "GOOS=plan9\nGOARCH=arm\n", goenv: saved, cgoEnabled: "1", src: cgo, want: true},
		"saved without cgo":      {file: "CGO_ENABLED=0\n", goenv: saved, src: cgo},
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(saved, []byte(tc.file), 0o600))
			t.Setenv("GOENV", tc.goenv)
			for key, value := range map[string]string{"GOFLAGS": tc.goflags, "GOOS": "", "GOARCH": "", "CGO_ENABLED": tc.cgoEnabled} {
				t.Setenv(key, value)
			}
			plain, _ := NewHost().Builds(tc.src, tc.src)
			assert.Equal(t, tc.want, plain)
		})
	}
}

// Without GOENV, the file is the one in the user's configuration folder.
func TestReadGoEnvDefaultFile(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, home)
	}
	t.Setenv("GOENV", "")
	dir, err := os.UserConfigDir()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "go"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go", "env"), []byte("GOFLAGS=-tags=special\n"), 0o600))
	assert.Equal(t, GoEnv{"GOFLAGS": "-tags=special"}, ReadGoEnv())
}

// The expected tags are those of go list with the same GOFLAGS.
func TestGoflagsTags(t *testing.T) {
	for goflags, want := range map[string][]string{
		"":                                    nil,
		"-mod=mod":                            nil,
		"-tags=alpha,beta":                    {"alpha", "beta"},
		"'-tags=alpha,beta'":                  {"alpha", "beta"},
		`"-tags=alpha,beta"`:                  {"alpha", "beta"},
		"'-tags=alpha beta'":                  {"alpha", "beta"},
		`"-tags='alpha' 'beta'"`:              {"alpha", "beta"},
		"-tags='alpha'":                       {"alpha"},
		"-v\t'-ldflags=-X a.b=c' --tags=beta": {"beta"},
		"'-ldflags=-X a.b=-tags=x -tags=y'":   nil,
		"-tags=alpha '-tags=beta'":            {"beta"},
		"-tags=alpha '-tags=beta":             nil,
	} {
		assert.Equal(t, want, goflagsTags(goflags), goflags)
	}
}
