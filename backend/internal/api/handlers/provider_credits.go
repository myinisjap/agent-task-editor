package handlers

import (
	"net/http"
	"sort"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

// Usage serves GET /providers/usage: the monthly credit state of every usage
// pool that has a limit. It is computed fresh (two cheap queries) so it works
// before the dispatcher's first sweep.
func (h *ProviderConfigsHandler) Usage(w http.ResponseWriter, r *http.Request) {
	credits, _, err := agent.LoadPoolCredits(r.Context(), h.q, time.Now())
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	pools := make([]*agent.PoolCredit, 0, len(credits))
	for _, c := range credits {
		pools = append(pools, c)
	}
	sort.Slice(pools, func(i, j int) bool { return pools[i].Pool < pools[j].Pool })
	JSON(w, http.StatusOK, map[string]any{"pools": pools})
}
