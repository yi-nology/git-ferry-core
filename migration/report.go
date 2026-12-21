package migration

// PrepareRepoReport 单个仓库对的 prepare 结果。
type PrepareRepoReport struct {
	RepoID        uint   `json:"repo_id"`
	SourceRepoKey string `json:"source_repo_key"`
	TargetRepoKey string `json:"target_repo_key"`
	SeedTaskKey   string `json:"seed_task_key,omitempty"`
	Seeded        bool   `json:"seeded"`
	Error         string `json:"error,omitempty"`
}

// PrepareReport 一次 PrepareMigration 的汇总。
type PrepareReport struct {
	CampaignID uint                `json:"campaign_id"`
	Passed     bool                `json:"passed"`
	Repos      []PrepareRepoReport `json:"repos"`
}

// CutoverRepoReport 单个仓库对的 cutover 结果。
type CutoverRepoReport struct {
	RepoID         uint          `json:"repo_id"`
	SourceRepoKey  string        `json:"source_repo_key"`
	TargetRepoKey  string        `json:"target_repo_key"`
	Frozen         bool          `json:"frozen"`
	Parity         *ParityReport `json:"parity,omitempty"`
	TargetWritable bool          `json:"target_writable"`
	Error          string        `json:"error,omitempty"`
}

// CutoverReport 一次 CutoverMigration 的汇总。
type CutoverReport struct {
	CampaignID uint                `json:"campaign_id"`
	Completed  bool                `json:"completed"`
	Repos      []CutoverRepoReport `json:"repos"`
}
