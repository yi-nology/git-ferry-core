package service

import (
	"context"

	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/git-ferry-core/model"
)

// seedRepoMetadata 元数据种子入口:按策略类型依次补齐 label/milestone/issue/comment。
// Task 4 会在 prepare 中接入并记录 seed_meta 运行记录;本函数自身幂等,
// 失败重试不会重复创建目标对象(映射断点续迁)。
func (s *Service) seedRepoMetadata(ctx context.Context, c *model.MigrationCampaign, policy model.MigrationPolicy,
	mr *model.MigrationRepo, srcPlat, tgtPlat *model.Platform, srcRepo, tgtRepo *model.Repo) error {
	_, err := s.runSeedRepoMetadata(ctx, c, policy, mr, srcPlat, tgtPlat, srcRepo, tgtRepo)
	return err
}

// runSeedRepoMetadata 同 seedRepoMetadata,但返回执行器以便调用方读取 degraded 警告。
func (s *Service) runSeedRepoMetadata(ctx context.Context, c *model.MigrationCampaign, policy model.MigrationPolicy,
	mr *model.MigrationRepo, srcPlat, tgtPlat *model.Platform, srcRepo, tgtRepo *model.Repo) (*metaSync, error) {
	e := newMetaSync(s, c, policy, mr, srcRepo, tgtRepo, srcPlat, tgtPlat)
	if err := e.requireMeta(); err != nil {
		return e, err
	}
	if err := e.seedAll(ctx); err != nil {
		return e, err
	}
	return e, nil
}

// seedAll 按策略类型执行种子;issue/pull_request 需要引用 label/milestone,
// 因此即使未显式请求 label/milestone 类型也会先确保其存在。
func (e *metaSync) seedAll(ctx context.Context) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	types := e.policy.MetadataTypes
	needIssues := model.HasMigrationMetadataType(types, model.MigrationMetadataIssue)
	needPRs := model.HasMigrationMetadataType(types, model.MigrationMetadataPullRequest)
	needLabels := model.HasMigrationMetadataType(types, model.MigrationMetadataLabel) || needIssues || needPRs
	needMilestones := model.HasMigrationMetadataType(types, model.MigrationMetadataMilestone) || needIssues || needPRs
	needComments := model.HasMigrationMetadataType(types, model.MigrationMetadataIssueComment)

	if needLabels {
		if err := e.seedLabels(ctx); err != nil {
			return errors.Wrap(err, "seed labels")
		}
	}
	if needMilestones {
		if err := e.seedMilestones(ctx); err != nil {
			return errors.Wrap(err, "seed milestones")
		}
	}
	if needIssues {
		if err := e.seedIssuesAndComments(ctx, needComments); err != nil {
			return errors.Wrap(err, "seed issues")
		}
	}
	return nil
}
