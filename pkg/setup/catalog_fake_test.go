package setup

import (
	"net/http"
	"testing"

	"github.com/Flockadoo/flockadoo/internal/testenv/fakeplatform"
)

// revisionPlatform is a fake platform that lists org/m at curSHA, an exabyte
// large so that nothing can start downloading it.
func revisionPlatform(t *testing.T) *fakeplatform.Platform {
	t.Helper()
	return catalogPlatform(t, map[string]any{
		"id": "e1", "alias": "org/m", "service_type": "vllm", "hf_repo": "org/m", "is_active": true, "min_size_bytes": 1_000_000,
		"revisions": []map[string]any{{"service_type": "vllm", "hf_repo": "org/m", "hf_revision": curSHA, "status": "current", "size_bytes": int64(1e18)}},
	})
}

func catalogPlatform(t *testing.T, entries ...map[string]any) *fakeplatform.Platform {
	t.Helper()
	plat := fakeplatform.New(t, "k")
	plat.Set(http.MethodGet, "/api/models/approved-builds", fakeplatform.JSON(http.StatusOK, map[string]any{"object": "list", "data": entries}))
	return plat
}
