package model

type CreateRepoRequest struct {
	ProjectID  uint   `json:"project_id"`
	Name       string `json:"name"`
	RemoteURL  string `json:"remoteUrl"`
	PlatformID uint   `json:"platformId"`
}

type UpdateRepoRequest struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

type TestConnectionResult struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

type PreviewSyncRequest struct {
	SourceRepoKey string `json:"sourceRepoKey"`
	SourceBranch  string `json:"sourceBranch"`
	TargetRepoKey string `json:"targetRepoKey"`
	TargetBranch  string `json:"targetBranch"`
}

type PreviewSyncResult struct {
	CanSync      bool   `json:"canSync"`
	SourceExists bool   `json:"sourceExists"`
	TargetExists bool   `json:"targetExists"`
	Message      string `json:"message"`
}
