package compat

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/engine"
	"github.com/Flockadoo/flockadoo/pkg/verify"
)

const compatibilityHelp = `Usage:
  flockadoo compatibility [flags]

Detect local hardware and list which approved Flockadoo models can run on this machine.
Does not start the provider daemon. Does not require an API key.

On Windows the catalog is llama.cpp (GGUF). On macOS the default is vLLM Metal.
On Linux it is vLLM; pass --engine llama_cpp for the llama.cpp builds.

Flags:
  --provider-type string   Filter catalog: vllm, llama_cpp, or empty for this OS
  --engine string          Filter by engine: vllm, vllm-metal, llama_cpp (default: from OS)
  --catalog-url string     Flockadoo API base URL (default: https://core.flockadoo.ai, or FLOCKADOO_URL)
  --offline-catalog path   Load catalog JSON from a local file instead of the network
  --json                   Emit machine-readable JSON
  --show-too-large         Include too_large models in table/JSON model list (default: true)
  --help                   Show this help
`

// Options configures the compatibility command.
type Options struct {
	ProviderType   string
	Engine         string
	CatalogURL     string
	OfflineCatalog string
	JSON           bool
	ShowTooLarge   bool
}

// Run parses args and prints the compatibility report to stdout.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("compatibility", flag.ContinueOnError)
	fs.SetOutput(stderr)

	opts := Options{
		ShowTooLarge: true,
	}
	fs.StringVar(&opts.ProviderType, "provider-type", "", "Filter by provider type: vllm, llama_cpp, or empty for this OS")
	fs.StringVar(&opts.Engine, "engine", "", "Filter by engine: vllm, vllm-metal, llama_cpp")
	fs.StringVar(&opts.CatalogURL, "catalog-url", "", "Flockadoo catalog base URL")
	fs.StringVar(&opts.OfflineCatalog, "offline-catalog", "", "Path to offline approved-builds JSON")
	fs.BoolVar(&opts.JSON, "json", false, "Emit JSON output")
	showTooLarge := fs.Bool("show-too-large", true, "Include too_large models in the model list")
	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, compatibilityHelp)
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	opts.ShowTooLarge = *showTooLarge

	if fs.NArg() > 0 {
		arg := fs.Arg(0)
		if arg == "help" || arg == "--help" {
			fs.Usage()
			return nil
		}
		return fmt.Errorf("unexpected argument: %s", arg)
	}

	pt := strings.ToLower(strings.TrimSpace(opts.ProviderType))
	if pt != "" && pt != "vllm" && pt != "llama_cpp" {
		return fmt.Errorf("--provider-type must be vllm, llama_cpp, or empty")
	}
	opts.ProviderType = pt
	eng := strings.ToLower(strings.TrimSpace(opts.Engine))
	if eng != "" && eng != "vllm" && eng != "vllm-metal" && eng != "llama_cpp" {
		return fmt.Errorf("--engine must be vllm, vllm-metal, llama_cpp, or empty")
	}
	opts.Engine = eng
	if opts.CatalogURL == "" {
		opts.CatalogURL = config.ResolvePlatformURL("", "")
	}

	return Execute(ctx, opts, stdout)
}

// Execute runs detection + scoring with the given options and writes the report to out.
func Execute(ctx context.Context, opts Options, out io.Writer) error {
	hw, err := Detect(ctx)
	if err != nil {
		return fmt.Errorf("hardware detection: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	catalogEntries, err := loadEntries(ctx, opts, hw.OS)
	if err != nil {
		return err
	}
	catalogEntries = filterEntriesForHost(catalogEntries, opts.Engine, hw.OS)

	results := scoreEntriesForHost(hw, catalogEntries, opts.Engine, hw.OS)
	report := BuildReport(hw, results, opts.ShowTooLarge)

	if opts.JSON {
		return WriteJSON(out, report)
	}
	return WriteTable(out, report)
}

func loadEntries(ctx context.Context, opts Options, goos string) ([]verify.CatalogEntry, error) {
	if opts.OfflineCatalog != "" {
		return LoadOfflineCatalog(opts.OfflineCatalog, opts.ProviderType)
	}
	if k, ok := engine.ParseKind(opts.Engine); ok && opts.ProviderType == "" {
		opts.ProviderType = engine.CatalogType(engine.RuntimeKind(goos, k))
	}
	return FetchCatalog(ctx, opts.CatalogURL, opts.ProviderType, "")
}

// scoreEntriesForHost scores each row for the engine that would serve it on
// this OS: the explicit --engine, or the per-service_type default.
func scoreEntriesForHost(hw *Hardware, entries []verify.CatalogEntry, engineKind, goos string) []ModelResult {
	if k, ok := engine.ParseKind(engineKind); ok {
		return ScoreModels(hw, entries, engine.RuntimeKind(goos, k))
	}
	out := make([]ModelResult, 0, len(entries))
	for _, e := range entries {
		out = append(out, ScoreModelFor(hw, e, engine.CompatKind(goos, e.ServiceType)))
	}
	return out
}

func filterEntriesForHost(entries []verify.CatalogEntry, engineKind, goos string) []verify.CatalogEntry {
	if engineKind != "" {
		if k, ok := engine.ParseKind(engineKind); ok {
			engineKind = string(engine.RuntimeKind(goos, k))
		}
		return verify.FilterByEngine(entries, engineKind)
	}
	out := make([]verify.CatalogEntry, 0, len(entries))
	for _, e := range entries {
		kind := engine.CompatKind(goos, e.ServiceType)
		if verify.SupportsEngine(e, string(kind)) {
			out = append(out, e)
		}
	}
	return out
}
