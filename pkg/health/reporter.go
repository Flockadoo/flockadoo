package health

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/Flockadoo/flockadoo/internal/config"
	"github.com/Flockadoo/flockadoo/pkg/engine"
	"github.com/Flockadoo/flockadoo/pkg/gpu"
	"github.com/Flockadoo/flockadoo/pkg/llm"
	"github.com/Flockadoo/flockadoo/pkg/logger"
	"github.com/Flockadoo/flockadoo/pkg/nodeapi"
	"github.com/Flockadoo/flockadoo/pkg/verify"
	"go.uber.org/zap"
)

// Reporter handles health reporting to the central system
type Reporter struct {
	config          *config.Config
	gpuMonitor      *gpu.Monitor
	llmClient       llm.Client
	verifier        *verify.Verifier
	client          *http.Client
	lastUpdateTime  time.Time
	lastUpdateMutex sync.Mutex

	displayedModelsMu sync.RWMutex
	displayedModels   []llm.Model

	benchmarkMu sync.Mutex
	benchmark   *BenchmarkSummary

	// lastRefusal is the last engine refusal logged, so a change is logged once.
	refusalMu   sync.Mutex
	lastRefusal string
}

const (
	ReportInterval = 3 * time.Minute
)

// HealthReport represents a health report to be sent to the central system
type HealthReport struct {
	Object       string            `json:"object"`
	Data         []llm.Model       `json:"data"`
	GPU          *gpu.GPUInfo      `json:"gpu"`
	ProviderType string            `json:"provider_type"`
	Benchmark    *BenchmarkSummary `json:"benchmark,omitempty"`
	// Engine is the configured kind: vllm, vllm-metal or llama_cpp.
	Engine string `json:"engine,omitempty"`
	// EngineVersion is what the running engine reports, e.g. 0.33.0 or b11770.
	EngineVersion string `json:"engine_version,omitempty"`
}

// BenchmarkSummary is the last concurrency measurement, stored by the server.
type BenchmarkSummary struct {
	Concurrency int       `json:"concurrency"`
	MeasuredAt  time.Time `json:"measured_at"`
	Levels      any       `json:"levels,omitempty"`
}

// SetVerifier attaches the model integrity verifier (optional).
func (r *Reporter) SetVerifier(v *verify.Verifier) {
	r.verifier = v
}

// NewReporter creates a new health reporter
func NewReporter(cfg *config.Config, gpuMonitor *gpu.Monitor, llmClient llm.Client) *Reporter {
	return &Reporter{
		config:     cfg,
		gpuMonitor: gpuMonitor,
		llmClient:  llmClient,
		client:     nodeapi.NewHTTPClient(10 * time.Second),
	}
}

// SetBenchmark attaches the last concurrency measurement to health reports.
func (r *Reporter) SetBenchmark(b *BenchmarkSummary) {
	r.benchmarkMu.Lock()
	r.benchmark = b
	r.benchmarkMu.Unlock()
}

const maxAdvertisedModels = 5

// advertiseModels keeps approved catalog models, at most 5. The server rejects a larger push.
func (r *Reporter) advertiseModels(models []llm.Model) []llm.Model {
	if r.verifier == nil {
		return models
	}
	cat := r.verifier.CatalogClient()
	kept := make([]llm.Model, 0, len(models))
	for _, model := range models {
		if _, ok := cat.Get(model.ID); !ok {
			logger.Info("not an approved model, not advertised", zap.String("model", model.ID))
			continue
		}
		kept = append(kept, model)
	}
	if len(kept) > maxAdvertisedModels {
		logger.Warn("serving more approved models than a health push allows; advertising the first 5",
			zap.Int("serving", len(kept)))
		kept = kept[:maxAdvertisedModels]
	}
	return kept
}

// SendHealthReport sends a health report to the central system
func (r *Reporter) SendHealthReport(ctx context.Context) error {
	if r.config.Provider.FlockRole == "worker" {
		if models, err := r.llmClient.ListModels(ctx); err != nil || models == nil {
			r.setDisplayedModels(nil)
		} else {
			r.setDisplayedModels(models.Models)
		}
		status := "red"
		kind, _ := engine.ParseKind(r.config.Provider.Engine)
		if engine.WorkerAlive(kind, r.config.Provider.EngineArgs) {
			status = "green"
		}
		return r.sendNodeHealth(ctx, status, r.gpuInfo(ctx), installedEngineVersion(ctx, r))
	}

	if r.verifier != nil {
		if err := r.verifier.RefreshCatalog(ctx); err != nil {
			logger.Warn("Failed to refresh approved model catalog", zap.Error(err))
		}
	}

	// Get health report
	report, err := r.GetHealthReport(ctx)
	if err != nil {
		return fmt.Errorf("failed to get health report: %w", err)
	}

	report.Data = r.advertiseModels(report.Data)

	logger.Info("Preparing to send health report", zap.Int("models", len(report.Data)))

	// Marshal report to JSON
	reportJSON, err := json.Marshal(report)
	if err != nil {
		return fmt.Errorf("failed to marshal report: %w", err)
	}

	// Log the full JSON payload (for debugging)
	logger.Debug("Health report JSON payload",
		zap.String("json_payload", string(reportJSON)))

	// Create request
	url := fmt.Sprintf("%s/api/provider/health", r.config.Provider.URL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewBuffer(reportJSON))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	// Add headers
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", r.config.Provider.APIKey))

	logger.Info("Sending health report to provider",
		zap.String("url", url))

	// Send request
	resp, err := r.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to send request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Check response status
	if resp.StatusCode != http.StatusOK {
		// Read and log response body for debugging
		respBody, readErr := io.ReadAll(resp.Body)
		if readErr == nil {
			logger.Error("Health report error response",
				zap.String("response", string(respBody)))
			if up := nodeapi.ParseUpgrade(resp.StatusCode, respBody); up != nil {
				return up
			}
		}
		return fmt.Errorf("request failed with status code: %d", resp.StatusCode)
	}

	// Update last update time
	r.lastUpdateMutex.Lock()
	r.lastUpdateTime = time.Now()
	r.lastUpdateMutex.Unlock()

	logger.Info("Successfully sent health report")
	return nil
}

// ReportStopping tells the server a flock worker is going down, so its flock
// turns red now instead of when its reports stop arriving. A solo flock or a
// head sends nothing: its tunnel closing already does that.
func (r *Reporter) ReportStopping(ctx context.Context) error {
	if r.config.Provider.FlockRole != "worker" {
		return nil
	}
	// No engine version: asking the binary can take seconds, and the process is exiting.
	return r.sendNodeHealth(ctx, "red", nil, "")
}

func (r *Reporter) sendNodeHealth(ctx context.Context, status string, gpuInfo *gpu.GPUInfo, engineVersion string) error {
	token := r.config.Provider.NodeToken
	if token == "" {
		return fmt.Errorf("worker node token is not set")
	}
	body, _ := json.Marshal(struct {
		Status        string       `json:"status"`
		GPU           *gpu.GPUInfo `json:"gpu,omitempty"`
		EngineVersion string       `json:"engine_version,omitempty"`
	}{Status: status, GPU: gpuInfo, EngineVersion: engineVersion})
	url := fmt.Sprintf("%s/api/provider/network/node/health", r.config.Provider.URL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		if up := nodeapi.ParseUpgrade(resp.StatusCode, msg); up != nil {
			return up
		}
		return fmt.Errorf("node health: %s", bytes.TrimSpace(msg[:min(len(msg), 512)]))
	}
	r.lastUpdateMutex.Lock()
	r.lastUpdateTime = time.Now()
	r.lastUpdateMutex.Unlock()
	return nil
}

// installedEngineVersion is a flock worker's engine version. A worker's
// headless rank serves no HTTP, so the binary is asked, with a deadline.
func installedEngineVersion(ctx context.Context, r *Reporter) string {
	kind, ok := engine.ParseKind(r.config.Provider.Engine)
	if !ok || kind != engine.KindVLLM {
		return ""
	}
	return engine.InstalledVersion(ctx, engine.BinPath(kind, r.config.Provider.EngineBin))
}

// GetHealthReport gets the current health report
func (r *Reporter) GetHealthReport(ctx context.Context) (*HealthReport, error) {
	// Get list of models
	models, err := r.llmClient.ListModels(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list models: %w", err)
	}

	enriched := r.enrichModels(ctx, models.Models)
	r.setDisplayedModels(enriched)

	gpuInfo := r.gpuInfo(ctx)

	r.benchmarkMu.Lock()
	bench := r.benchmark
	r.benchmarkMu.Unlock()

	report := &HealthReport{
		Object:       "list",
		Data:         enriched,
		GPU:          gpuInfo,
		ProviderType: r.config.PlatformType(),
		Benchmark:    bench,
	}
	report.Engine, report.EngineVersion = r.runningEngine(ctx)
	// An engine older than Flockadoo supports serves no model through it: the
	// report advertises none, so the server stops routing to them, and the
	// verifier refuses any request that still arrives.
	if refusal := r.engineRefusal(report.Engine, report.EngineVersion); refusal != "" {
		report.Data = []llm.Model{}
	}

	return report, nil
}

// engineRefusal is why the running engine may not serve, or "" when it may.
// It passes the answer to the verifier and logs when it changes.
func (r *Reporter) engineRefusal(kind, version string) string {
	refusal := ""
	if k, ok := engine.ParseKind(kind); ok {
		if err := engine.CheckVersion(k, version); err != nil {
			refusal = err.Error()
		}
	}
	if r.verifier != nil {
		r.verifier.SetEngineRefusal(refusal)
	}
	r.refusalMu.Lock()
	changed := refusal != r.lastRefusal
	r.lastRefusal = refusal
	r.refusalMu.Unlock()
	if changed {
		if refusal != "" {
			logger.Error("Not serving: the running engine is not supported", zap.String("reason", refusal))
		} else {
			logger.Info("The running engine is supported again; serving", zap.String("engine", kind), zap.String("version", version))
		}
	}
	return refusal
}

// EngineRefusal is why the running engine was refused at the last report, or ""
// when it may serve, for the local status display.
func (r *Reporter) EngineRefusal() string {
	r.refusalMu.Lock()
	defer r.refusalMu.Unlock()
	return r.lastRefusal
}

// engineVersioner is the engine client's version lookup (llm.VLLMClient).
type engineVersioner interface {
	EngineVersion(ctx context.Context, llamaServer bool) string
}

// runningEngine is the configured engine kind and the release the running engine
// reports. The engine has just answered ListModels, so this is one more local call.
// A failed lookup leaves the version empty; it never holds up or fails the report.
func (r *Reporter) runningEngine(ctx context.Context) (kind, version string) {
	k, ok := engine.ParseKind(r.config.Provider.Engine)
	if !ok {
		return "", ""
	}
	if v, ok := r.llmClient.(engineVersioner); ok {
		version = v.EngineVersion(ctx, k == engine.KindLlamaCpp)
	}
	return string(k), version
}

func (r *Reporter) gpuInfo(ctx context.Context) *gpu.GPUInfo {
	info := &gpu.GPUInfo{
		ProductName:   "Unknown",
		DriverVersion: "Unknown",
		CUDAVersion:   "Unknown",
	}
	if r.gpuMonitor != nil {
		got, err := r.gpuMonitor.GetGPUInfo(ctx)
		if err != nil {
			logger.Error("Failed to get GPU information", zap.Error(err))
		} else if got != nil {
			info = got
		}
	}
	return info
}

// GetLastUpdateTime gets the time of the last successful health update
func (r *Reporter) GetLastUpdateTime() time.Time {
	r.lastUpdateMutex.Lock()
	defer r.lastUpdateMutex.Unlock()
	return r.lastUpdateTime
}

// GetDisplayedModels returns the last cached model status snapshot.
func (r *Reporter) GetDisplayedModels() []llm.Model {
	r.displayedModelsMu.RLock()
	defer r.displayedModelsMu.RUnlock()
	if len(r.displayedModels) == 0 {
		return nil
	}
	out := make([]llm.Model, len(r.displayedModels))
	copy(out, r.displayedModels)
	return out
}

func (r *Reporter) enrichModels(ctx context.Context, models []llm.Model) []llm.Model {
	if r.verifier == nil {
		return models
	}
	return r.verifier.ApplyToModels(ctx, r.llmClient, models)
}

func (r *Reporter) setDisplayedModels(models []llm.Model) {
	r.displayedModelsMu.Lock()
	r.displayedModels = models
	r.displayedModelsMu.Unlock()
}
