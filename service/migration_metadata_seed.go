package service

import (
	"context"

	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/git-ferry-core/model"
)

// seedRepoMetadata 元数据种子入口:按策略类型依次补齐 labels/milestones/
// issues/change requests/releases/settings/protections/members。prepare 阶段已接入
// 并记录 seed_meta 运行记录;本函数自身幂等,失败重试不会重复创建目标对象
// (映射断点续迁/目标侧收养)。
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

// seedAll 按策略类型执行种子,顺序固定:
// labels → milestones → issues+change requests(交错,含各自评论/备注) →
// releases → settings → protected branches → members。
// issue/pull_request 需要引用 label/milestone,因此即使未显式请求
// label/milestone 类型也会先确保其存在。wiki_page 不通过 API 种子
// (由 prepare 的托管 SyncTask.SyncWiki 开关承载)。
func (e *metaSync) seedAll(ctx context.Context) error {
	if err := e.requireMeta(); err != nil {
		return err
	}
	types := e.policy.MetadataTypes
	needIssues := model.HasMigrationMetadataType(types, model.MigrationMetadataIssue)
	needPRs := model.HasMigrationMetadataType(types, model.MigrationMetadataPullRequest)
	needLabels := model.HasMigrationMetadataType(types, model.MigrationMetadataLabel) || needIssues || needPRs
	needMilestones := model.HasMigrationMetadataType(types, model.MigrationMetadataMilestone) || needIssues || needPRs
	needIssueComments := model.HasMigrationMetadataType(types, model.MigrationMetadataIssueComment)
	needCRComments := model.HasMigrationMetadataType(types, model.MigrationMetadataCRComment)
	needReleases := model.HasMigrationMetadataType(types, model.MigrationMetadataRelease)
	needSettings := model.HasMigrationMetadataType(types, model.MigrationMetadataSetting)
	needProtections := model.HasMigrationMetadataType(types, model.MigrationMetadataProtectedBranch)
	needMembers := model.HasMigrationMetadataType(types, model.MigrationMetadataMember)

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
	if needIssues || needPRs {
		if err := e.seedIssuesAndCRs(ctx, needIssues, needPRs, needIssueComments, needCRComments); err != nil {
			return errors.Wrap(err, "seed issues and change requests")
		}
	}
	if needReleases {
		if err := e.seedReleases(ctx); err != nil {
			return errors.Wrap(err, "seed releases")
		}
	}
	if needSettings {
		if err := e.seedSettings(ctx); err != nil {
			return errors.Wrap(err, "seed settings")
		}
	}
	if needProtections {
		if err := e.seedProtectedBranches(ctx); err != nil {
			return errors.Wrap(err, "seed protected branches")
		}
	}
	if needMembers {
		if err := e.seedMembers(ctx); err != nil {
			return errors.Wrap(err, "seed members")
		}
	}
	return nil
}
