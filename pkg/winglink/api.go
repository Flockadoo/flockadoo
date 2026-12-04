package winglink

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Flockadoo/flockadoo/pkg/nodeapi"
)

type enrollResult struct {
	LoginServer string `json:"login_server"`
	AuthKey     string `json:"auth_key"`
	Role        string `json:"role"`
	NodeToken   string `json:"node_token"`
	Network     string `json:"network"`
}

type sessionResult struct {
	Mode             string `json:"flock_mode"`
	Role             string `json:"role"`
	Name             string `json:"name"`
	Model            string `json:"model"`
	ModelDisplayName string `json:"model_display_name"`
	ServiceType      string `json:"service_type"`
	LoginServer      string `json:"login_server"`
	VLLMVersion      string `json:"vllm_version"`
	MasterGPU        string `json:"master_gpu"`
}

func FetchSession(ctx context.Context, base, apiKey string) (sessionResult, error) {
	var out sessionResult
	err := doJSON(ctx, base, http.MethodGet, "/api/provider/network/session", apiKey, nil, &out)
	return out, err
}

func Enroll(ctx context.Context, base, apiKey string) (enrollResult, error) {
	var out enrollResult
	err := doJSON(ctx, base, http.MethodPost, "/api/provider/network/enroll", apiKey, map[string]string{}, &out)
	return out, err
}

func PreviewJoin(ctx context.Context, base, code string) (sessionResult, error) {
	var out sessionResult
	err := doJSON(ctx, base, http.MethodPost, "/api/provider/network/join/preview", "", map[string]string{"code": code}, &out)
	return out, err
}

func Exchange(ctx context.Context, base, code string) (enrollResult, error) {
	var out enrollResult
	err := doJSON(ctx, base, http.MethodPost, "/api/provider/network/join", "", map[string]string{"code": code}, &out)
	return out, err
}

func ReportIP(ctx context.Context, base, token string, worker bool, ip, nodeID string, gpu any, engineVersion string) error {
	path := "/api/provider/network/ip"
	if worker {
		path = "/api/provider/network/node/ip"
	}
	body := map[string]any{
		"winglink_ip":       ip,
		"headscale_node_id": nodeID,
	}
	if gpu != nil {
		body["gpu"] = gpu
	}
	if strings.TrimSpace(engineVersion) != "" {
		body["engine_version"] = strings.TrimSpace(engineVersion)
	}
	return doJSON(ctx, base, http.MethodPost, path, token, body, nil)
}

func FetchEngine(ctx context.Context, base, token string, worker bool) (Remote, error) {
	path := "/api/provider/network/engine"
	if worker {
		path = "/api/provider/network/node/engine"
	}
	var out Remote
	if err := doJSON(ctx, base, http.MethodGet, path, token, nil, &out); err != nil {
		return Remote{}, err
	}
	if err := out.check(); err != nil {
		return Remote{}, err
	}
	return out, nil
}

// apiTimeout bounds every network API call; apiClient's own timeout matches it.
const apiTimeout = 15 * time.Second

var apiClient = nodeapi.NewHTTPClient(apiTimeout)

func doJSON(ctx context.Context, base, method, path, token string, body any, dest any) error {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := apiClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("%s %s: %s", method, path, strings.TrimSpace(string(msg)))
	}
	if dest == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(dest)
}
