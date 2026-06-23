package vault

// Cross-vault aggregates (IMPLEMENTATION-PLAN.md §5 "phase ≥4"): run a read op
// over several vaults in one call so the agent needn't loop. Selection rules
// (VaultSet.Select): an explicit vaultIDs list is honored verbatim (explicit-only
// vaults included when named); an empty list defaults to AggregateVaults() — every
// vault EXCEPT the explicit-only ones. A per-vault failure is reported in that
// group's `error` field rather than failing the whole call.

// SearchGroup is one vault's slice of a search_all_vaults result.
type SearchGroup struct {
	VaultID   string `json:"vaultId"`
	VaultName string `json:"vaultName"`
	Hits      []Hit  `json:"hits"`
	Error     string `json:"error,omitempty"`
}

// StatsGroup is one vault's slice of a get_all_vault_stats result.
type StatsGroup struct {
	VaultID   string     `json:"vaultId"`
	VaultName string     `json:"vaultName"`
	Stats     VaultStats `json:"stats"`
	Error     string     `json:"error,omitempty"`
}

// TagsGroup is one vault's slice of a list_all_vault_tags result.
type TagsGroup struct {
	VaultID   string     `json:"vaultId"`
	VaultName string     `json:"vaultName"`
	Tags      []TagCount `json:"tags"`
	Error     string     `json:"error,omitempty"`
}

// SearchAll runs Search over the selected vaults (opts.Limit applies per vault).
func (s *VaultSet) SearchAll(opts SearchOpts, vaultIDs []string) ([]SearchGroup, error) {
	vs, err := s.Select(vaultIDs)
	if err != nil {
		return nil, err
	}
	out := make([]SearchGroup, 0, len(vs))
	for _, v := range vs {
		g := SearchGroup{VaultID: v.ID, VaultName: v.Name, Hits: []Hit{}}
		if hits, err := v.Search(opts); err != nil {
			g.Error = err.Error()
		} else {
			g.Hits = hits
		}
		out = append(out, g)
	}
	return out, nil
}

// StatsAll runs Stats over the selected vaults.
func (s *VaultSet) StatsAll(vaultIDs []string) ([]StatsGroup, error) {
	vs, err := s.Select(vaultIDs)
	if err != nil {
		return nil, err
	}
	out := make([]StatsGroup, 0, len(vs))
	for _, v := range vs {
		g := StatsGroup{VaultID: v.ID, VaultName: v.Name}
		if st, err := v.Stats(); err != nil {
			g.Error = err.Error()
		} else {
			g.Stats = st
		}
		out = append(out, g)
	}
	return out, nil
}

// TagsAll runs AllTags over the selected vaults.
func (s *VaultSet) TagsAll(vaultIDs []string) ([]TagsGroup, error) {
	vs, err := s.Select(vaultIDs)
	if err != nil {
		return nil, err
	}
	out := make([]TagsGroup, 0, len(vs))
	for _, v := range vs {
		g := TagsGroup{VaultID: v.ID, VaultName: v.Name, Tags: []TagCount{}}
		if tags, err := v.AllTags(); err != nil {
			g.Error = err.Error()
		} else {
			g.Tags = tags
		}
		out = append(out, g)
	}
	return out, nil
}
