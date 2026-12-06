package serverless

import (
	"fmt"
	"path"
	"strings"

	esbuild "github.com/evanw/esbuild/pkg/api"
)

// Bundle compiles a project module graph into a single CommonJS script with the
// platform SDK left external, so the runtime can resolve "sdk" and its
// submodules itself. sources maps module names (paths under tgcloud/ without the
// .js suffix) to their source code.
//
// The rules mirror the platform: only relative imports ending in .js and the
// "sdk" family resolve; any other bare import is a build error.
func Bundle(entry string, sources map[string]string) (string, error) {
	if !ValidateModuleName(entry) {
		return "", fmt.Errorf("serverless: invalid entry module %q", entry)
	}
	if _, ok := sources[entry]; !ok {
		return "", fmt.Errorf("serverless: entry module %q not in sources", entry)
	}

	result := esbuild.Build(esbuild.BuildOptions{
		EntryPoints: []string{entry + ".js"},
		Bundle:      true,
		Write:       false,
		Format:      esbuild.FormatCommonJS,
		Platform:    esbuild.PlatformNeutral,
		Target:      esbuild.ESNext,
		External:    []string{"sdk", "sdk/*"},
		Plugins:     []esbuild.Plugin{virtualModules{sources: sources}.plugin()},
		LogLevel:    esbuild.LogLevelSilent,
	})
	if len(result.Errors) > 0 {
		return "", fmt.Errorf("serverless: %s", result.Errors[0].Text)
	}
	if len(result.OutputFiles) != 1 {
		return "", fmt.Errorf("serverless: unexpected bundler output (%d files)", len(result.OutputFiles))
	}
	return string(result.OutputFiles[0].Contents), nil
}

// virtualModules serves the project's modules to esbuild from memory.
type virtualModules struct {
	sources map[string]string
}

func (v virtualModules) plugin() esbuild.Plugin {
	const namespace = "tgcloud"
	return esbuild.Plugin{
		Name: "tgcloud-virtual",
		Setup: func(build esbuild.PluginBuild) {
			build.OnResolve(esbuild.OnResolveOptions{Filter: `.*`}, func(args esbuild.OnResolveArgs) (esbuild.OnResolveResult, error) {
				switch {
				case args.Kind == esbuild.ResolveEntryPoint:
					return esbuild.OnResolveResult{Path: canonicalModulePath(args.Path), Namespace: namespace}, nil
				case strings.HasPrefix(args.Path, "."):
					joined := path.Join(path.Dir(args.Importer), args.Path)
					return esbuild.OnResolveResult{Path: canonicalModulePath(joined), Namespace: namespace}, nil
				default:
					// Bare imports fall through: "sdk"/"sdk/*" are external, and
					// anything else fails to resolve, which is the platform rule.
					return esbuild.OnResolveResult{}, nil
				}
			})
			build.OnLoad(esbuild.OnLoadOptions{Filter: `.*`, Namespace: namespace}, func(args esbuild.OnLoadArgs) (esbuild.OnLoadResult, error) {
				name := strings.TrimSuffix(args.Path, ".js")
				source, ok := v.sources[name]
				if !ok {
					return esbuild.OnLoadResult{}, fmt.Errorf("serverless: could not resolve %q", name)
				}
				contents := source
				return esbuild.OnLoadResult{Contents: &contents, Loader: esbuild.LoaderJS}, nil
			})
		},
	}
}

// canonicalModulePath normalizes an on-disk-style path to a module path with a
// .js extension, e.g. "handlers/../lib/fmt.js" -> "lib/fmt.js".
func canonicalModulePath(p string) string {
	cleaned := path.Clean(p)
	if !strings.HasSuffix(cleaned, ".js") {
		cleaned += ".js"
	}
	return cleaned
}
