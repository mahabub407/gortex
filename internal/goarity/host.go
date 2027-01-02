package goarity

import (
	"cmp"
	"go/build"
	"os"
	"path/filepath"
	"strings"
)

// Host is the build that a plain `go build` on this system makes.
type Host struct{ ctx build.Context }

// NewHost reads the settings of that build: the platform, cgo and the tags of
// GOFLAGS. It reads a file, so a caller with many questions keeps the Host.
func NewHost() Host {
	env, ctx := ReadGoEnv(), build.Default
	ctx.GOOS = cmp.Or(env.Get("GOOS"), ctx.GOOS)
	ctx.GOARCH = cmp.Or(env.Get("GOARCH"), ctx.GOARCH)
	switch env.Get("CGO_ENABLED") {
	case "1":
		ctx.CgoEnabled = true
	case "0":
		ctx.CgoEnabled = false
	default: // as in go/build, off for another platform
		ctx.CgoEnabled = ctx.CgoEnabled && ctx.GOOS == build.Default.GOOS && ctx.GOARCH == build.Default.GOARCH
	}
	ctx.BuildTags = append(ctx.BuildTags[:len(ctx.BuildTags):len(ctx.BuildTags)], goflagsTags(env.Get("GOFLAGS"))...)
	return Host{ctx}
}

// Builds reports whether the build includes both files: plain with no tags but
// those of GOFLAGS, tagged with some set of the tags that the files name. A plain
// build counts as tagged, too. With more tags than maxCustomTags, tagged can be
// true for files whose tags contradict each other.
func (h Host) Builds(a, b Source) (plain, tagged bool) {
	ctx := h.ctx
	if includes(ctx, a) && includes(ctx, b) {
		return true, true
	}
	custom, _, _ := mentionedTags(a, b)
	if len(custom) > maxCustomTags {
		a, b, custom = withoutTags(a, custom), withoutTags(b, custom), nil
	}
	for set := range 1 << len(custom) {
		ctx.BuildTags = nil
		for i, tag := range custom {
			if set&(1<<i) != 0 {
				ctx.BuildTags = append(ctx.BuildTags, tag)
			}
		}
		if includes(ctx, a) && includes(ctx, b) {
			return false, true
		}
	}
	return false, false
}

// GoEnv has the settings that `go env -w` saved in the user's go/env file.
type GoEnv map[string]string

// ReadGoEnv reads that file, or the one that GOENV names. Without one, or with
// GOENV=off, there are no saved settings.
func ReadGoEnv() GoEnv {
	file := os.Getenv("GOENV")
	switch file {
	case "off":
		return nil
	case "":
		dir, err := os.UserConfigDir()
		if err != nil {
			return nil
		}
		file = filepath.Join(dir, "go", "env")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	env := GoEnv{}
	for line := range strings.Lines(string(data)) {
		// The go command ignores any line that doesn't start with a name.
		if key, value, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "="); ok && key != "" && 'A' <= key[0] && key[0] <= 'Z' {
			env[key] = value
		}
	}
	return env
}

// Get returns a setting as the go command does: one of the environment that is
// not empty comes before a saved one.
func (e GoEnv) Get(key string) string {
	return cmp.Or(os.Getenv(key), e[key])
}
