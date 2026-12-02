package health

import "sync"

// credHeuristicOnly lists providers whose credential detection is a weak
// heuristic (many possible env keys), so a missing-credentials warn must not
// block ProviderReady.
var credHeuristicOnly = map[string]bool{"qwen_code": true, "opencode": true}

func providerBinary(p string) string {
	switch p {
	case "codex_cli":
		return "codex"
	case "qwen_code":
		return "qwen"
	case "antigravity":
		return "agy"
	}
	return p
}

// demoteUnused turns error/warn into info for providers no enabled agent uses.
func demoteUnused(c Check) Check {
	if c.Status == StatusError || c.Status == StatusWarn {
		c.Status = StatusInfo
		c.Detail += "; not used by any enabled agent"
	}
	return c
}

// providerChecks builds a row per provider. Version lookups run concurrently
// and only for binaries on PATH; they never change status.
func providerChecks(in Input, deps Deps, providers []string) []Check {
	out := make([]Check, len(providers))
	var wg sync.WaitGroup
	for i, p := range providers {
		used := in.Providers[p]
		if p == "claude" && len(in.Providers) == 0 {
			used = true // fresh install: claude is the default provider
		}
		c, _ := ProviderCheck(p, in, deps)
		if !used {
			c = demoteUnused(c)
		}
		out[i] = c
		bin := providerBinary(p)
		if deps.CLIVersion == nil {
			continue
		}
		if _, err := deps.LookPath(bin); err != nil {
			continue
		}
		wg.Add(1)
		go func(i int, bin string) {
			defer wg.Done()
			if v, ok := deps.CLIVersion(bin); ok && v != "" {
				out[i].Detail += " (version " + v + ")"
			}
		}(i, bin)
	}
	wg.Wait()
	return out
}
